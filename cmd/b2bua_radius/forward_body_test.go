package main

import (
	"bytes"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Run the actual B2BUA in a child process so the test exercises SIP ingress,
// codec filtering, routing and egress without requiring RADIUS or RTPproxy.
func TestForwardBodyChild(t *testing.T) {
	if os.Getenv("B2BUA_FORWARD_BODY_CHILD") != "1" {
		return
	}
	flag.CommandLine = flag.NewFlagSet("b2bua", flag.ExitOnError)
	os.Args = append([]string{os.Args[0]}, os.Args[3:]...)
	main()
	os.Exit(1)
}

func udpListener(t *testing.T) *net.UDPConn {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestForwardBodyWithoutRtpProxy(t *testing.T) {
	const sdp = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio 30000 RTP/AVP 0 8\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\n"
	for _, tc := range []struct {
		name, allowed, route string
		filtered             bool
	}{
		{name: "no filter"},
		{name: "filter", allowed: "0", filtered: true},
		{name: "route disables RTP proxy", allowed: "0", route: ";rtpp=0", filtered: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := udpListener(t)
			sender := udpListener(t)
			// Reserve a free port for the child listener, then release it.
			listener := udpListener(t)
			port := listener.LocalAddr().(*net.UDPAddr).Port
			listener.Close()
			dir := t.TempDir()
			args := []string{"-test.run=^TestForwardBodyChild$", "--", "-f", "-u", "-A", "0",
				"-p", strconv.Itoa(port),
				"-s", fmt.Sprintf("127.0.0.1:%d%s", target.LocalAddr().(*net.UDPAddr).Port, tc.route),
				"-c", filepath.Join(dir, "cli.sock"), "-P", filepath.Join(dir, "pid"),
				"-L", filepath.Join(dir, "sip.log")}
			if tc.allowed != "" {
				args = append(args, "-F", tc.allowed)
			}
			child := exec.Command(os.Args[0], args...)
			child.Env = append(os.Environ(), "B2BUA_FORWARD_BODY_CHILD=1")
			var output bytes.Buffer
			child.Stdout, child.Stderr = &output, &output
			if err := child.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { child.Process.Kill(); child.Wait() })

			srcPort := sender.LocalAddr().(*net.UDPAddr).Port
			invite := fmt.Sprintf("INVITE sip:123@127.0.0.1:%d SIP/2.0\r\n"+
				"Via: SIP/2.0/UDP 127.0.0.1:%d;branch=z9hG4bK-forward-body\r\n"+
				"Max-Forwards: 70\r\nFrom: <sip:alice@127.0.0.1>;tag=forward-body\r\n"+
				"To: <sip:123@127.0.0.1>\r\nCall-ID: forward-body@127.0.0.1\r\n"+
				"CSeq: 1 INVITE\r\nContact: <sip:alice@127.0.0.1:%d>\r\n"+
				"Content-Type: application/sdp\r\nContent-Length: %d\r\n\r\n%s",
				port, srcPort, srcPort, len(sdp), sdp)
			dst := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}
			buf := make([]byte, 65535)
			var n int
			var err error
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
				sender.WriteToUDP([]byte(invite), dst)
				target.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
				n, _, err = target.ReadFromUDP(buf)
				if err == nil {
					break
				}
			}
			if err != nil {
				t.Fatalf("no outgoing INVITE: %v; child: %s", err, output.String())
			}
			head, body, ok := strings.Cut(string(buf[:n]), "\r\n\r\n")
			if !ok || !strings.HasPrefix(head, "INVITE ") {
				t.Fatalf("unexpected outgoing message: %q", buf[:n])
			}
			expected := "m=audio 30000 RTP/AVP 0 8"
			if tc.filtered {
				expected = "m=audio 30000 RTP/AVP 0"
			}
			if !strings.Contains(body, expected+"\r\n") {
				t.Errorf("SDP offer missing or codecs not filtered: %q", body)
			}
			if tc.filtered && strings.Contains(body, "a=rtpmap:8 ") {
				t.Errorf("filtered-out codec remains in SDP: %q", body)
			}
			if !strings.Contains(strings.ToLower(head), fmt.Sprintf("content-length: %d\r\n", len(body))) &&
				!strings.HasSuffix(strings.ToLower(head), fmt.Sprintf("content-length: %d", len(body))) {
				t.Errorf("missing or incorrect Content-Length for %d-byte body: %q", len(body), head)
			}
		})
	}
}
