package main

import (
	"sync"
	"testing"
	"time"

	sippy "github.com/sippy/go-b2bua/sippy"
	sippy_cli "github.com/sippy/go-b2bua/sippy/cli"
	sippy_conf "github.com/sippy/go-b2bua/sippy/conf"
	sippy_header "github.com/sippy/go-b2bua/sippy/headers"
	sippy_log "github.com/sippy/go-b2bua/sippy/log"
	sippy_time "github.com/sippy/go-b2bua/sippy/time"
	sippy_types "github.com/sippy/go-b2bua/sippy/types"
)

// Only cancellation is needed: the test starts with an outgoing INVITE
// already in Trying, without opening sockets or creating transactions.
type timeoutTransaction struct {
	sippy_types.ClientTransaction
	cancelled bool
}

func (tr *timeoutTransaction) Cancel(...sippy_header.SipHeader) { tr.cancelled = true }

type timeoutEvents struct{ disconnects int }

func (events *timeoutEvents) RecvEvent(event sippy_types.CCEvent, _ sippy_types.UA) {
	if _, ok := event.(*sippy.CCEventDisconnect); ok {
		events.disconnects++
	}
}

type timeoutCLI struct {
	sippy_cli.CLIManagerIface
	reply string
}

func (cli *timeoutCLI) Send(reply string) { cli.reply = reply }

func TestRTPTimeoutDeliversDisconnectBefore487(t *testing.T) {
	config := sippy_conf.NewConfig(sippy_log.NewErrorLogger(), nil)
	cc := &callController{lock: new(sync.Mutex), proxied: true, state: CCStateARComplete}
	cmap := &CallMap{ccmap: map[int64]*callController{55: cc}}
	events := &timeoutEvents{}
	// No transaction-manager methods are needed for this call without a Call-ID.
	ua := sippy.NewUA(struct {
		sippy_types.SipTransactionManager
	}{}, config, nil, events, cc.lock, nil)
	cc.uaO = ua
	tr := &timeoutTransaction{}
	ua.SetClientTransaction(tr)
	ua.ChangeState(sippy.NewUacStateTrying(ua, config), nil)

	now, err := sippy_time.NewMonoTime()
	if err != nil {
		t.Fatal(err)
	}
	response, err := sippy.ParseSipResponse([]byte("SIP/2.0 487 Request Terminated\r\n"+
		"Via: SIP/2.0/UDP 127.0.0.1:5060;branch=z9hG4bK-timeout\r\n"+
		"From: <sip:alice@localhost>;tag=alice\r\nTo: <sip:bob@localhost>;tag=bob\r\n"+
		"Call-ID: timeout\r\nCSeq: 1 INVITE\r\nContent-Length: 0\r\n\r\n"), now, config)
	if err != nil {
		t.Fatal(err)
	}

	responseDone := make(chan struct{})
	ua.SetDeadCb(func() { cmap.DropCC(55) }) // synchronous callback must be able to take ccmap_lock
	ua.SetDiscCb(func(*sippy_time.MonoTime, string, int, sippy_types.SipRequest) {
		// This callback runs after CANCEL but before pending disconnect events
		// are emitted. Process a competing 487 now if the session is unlocked;
		// otherwise it must wait, just like the SIP response processing path.
		// TryLock avoids sleeps and avoids waiting on a lock held by this callback.
		if cc.lock.TryLock() {
			ua.RecvResponse(response, tr)
			cc.lock.Unlock()
			close(responseDone)
		} else {
			go func() {
				cc.lock.Lock()
				defer cc.lock.Unlock()
				ua.RecvResponse(response, tr)
				close(responseDone)
			}()
		}
	})

	cli := &timeoutCLI{}
	commandDone := make(chan struct{})
	go func() {
		cmap.RecvCommand(cli, "r 55")
		close(commandDone)
	}()
	for _, done := range []<-chan struct{}{commandDone, responseDone} {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("RTP timeout or 487 processing deadlocked")
		}
	}
	cc.lock.Lock()
	defer cc.lock.Unlock()
	if cli.reply != "OK\n" || !tr.cancelled {
		t.Fatalf("reply = %q, CANCEL sent = %v", cli.reply, tr.cancelled)
	}
	if ua.GetState() != sippy_types.UA_STATE_DEAD {
		t.Fatalf("outgoing UA state = %v, want Dead", ua.GetState())
	}
	if events.disconnects != 1 {
		t.Fatalf("controller received %d disconnect events, want 1 (487 must not discard the pending disconnect)", events.disconnects)
	}
}
