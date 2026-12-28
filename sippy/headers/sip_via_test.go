package sippy_header

import "testing"

func TestSipViaSentByPort(t *testing.T) {
	for _, host := range []string{"192.0.2.1", "[2001:db8::1]"} {
		for _, port := range []string{"1", "5060", "65535", ""} {
			sentBy := host
			if port != "" {
				sentBy += ":" + port
			}
			t.Run(sentBy, func(t *testing.T) {
				via := &SipVia{compactName: _sip_via_name, string_body: "SIP/2.0/UDP " + sentBy + ";branch=z9hG4bK-test"}
				body, err := via.GetBody()
				if err != nil {
					t.Fatal(err)
				}
				if body.host.String() != host {
					t.Fatalf("host = %q, want %q", body.host.String(), host)
				}
				if port == "" {
					if body.port != nil {
						t.Fatal("omitted port must remain unspecified")
					}
				} else if body.port == nil || body.port.String() != port {
					t.Fatalf("port = %v, want %s", body.port, port)
				}
			})
		}
		for _, port := range []string{"0", "-1", "65536", "99999", "abc"} {
			t.Run(host+":"+port, func(t *testing.T) {
				via := &SipVia{compactName: _sip_via_name, string_body: "SIP/2.0/UDP " + host + ":" + port}
				if _, err := via.GetBody(); err == nil {
					t.Fatal("invalid port accepted")
				}
			})
		}
	}
}
