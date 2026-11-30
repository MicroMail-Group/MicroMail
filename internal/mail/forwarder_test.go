package mail

import (
	"os"
	"testing"

	"micromail/internal/config"
	"micromail/internal/store"
)

func TestForwarderExpansionInboundAndOutbound(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "micromail-fwd-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	st, err := store.Open(tempDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	cfg := &config.Config{
		MailDomain:   "primary.com",
		MailHostname: "mail.primary.com",
		DataDir:      tempDir,
		DKIMSelector: "default",
	}

	_, _ = st.EnsurePrimaryDomain("primary.com", "default", "")
	sender, err := st.CreateUser("sender@primary.com", "pass", "Sender")
	if err != nil {
		t.Fatalf("CreateUser sender: %v", err)
	}
	target, err := st.CreateUser("alice@primary.com", "pass", "Alice")
	if err != nil {
		t.Fatalf("CreateUser target: %v", err)
	}

	if _, err := st.CreateForwarder("sales@primary.com", []string{"alice@primary.com"}, false, true); err != nil {
		t.Fatalf("CreateForwarder: %v", err)
	}

	out := NewOutboundQueue(cfg, st, nil)

	// 1. Outbound/Webmail send to a local forwarder address must expand and deliver to alice@primary.com
	raw := []byte("From: sender@primary.com\r\nTo: sales@primary.com\r\nSubject: Webmail Forward Test\r\n\r\nHello sales!\r\n")
	if err := out.EnqueueAndSend(sender, sender.Email, []string{"sales@primary.com"}, raw); err != nil {
		t.Fatalf("EnqueueAndSend: %v", err)
	}

	inboxThreads, err := st.ListThreads(target.ID, "INBOX", 10, 0)
	if err != nil || len(inboxThreads) != 1 {
		t.Fatalf("expected 1 thread in alice's INBOX from webmail forwarder, got %d (err: %v)", len(inboxThreads), err)
	}

	// 2. Inbound SMTP delivery to a local forwarder address must expand and deliver to alice@primary.com
	srv := &SMTPServer{cfg: cfg, store: st, outbound: out}
	inboundRaw := []byte("From: ext@example.org\r\nTo: sales@primary.com\r\nSubject: Inbound Forward Test\r\n\r\nExternal inquiry\r\n")
	if err := srv.processInbound("ext@example.org", []string{"sales@primary.com"}, inboundRaw, nil); err != nil {
		t.Fatalf("processInbound: %v", err)
	}

	inboxThreads, err = st.ListThreads(target.ID, "INBOX", 10, 0)
	if err != nil || len(inboxThreads) != 2 {
		t.Fatalf("expected 2 threads in alice's INBOX after inbound forwarder, got %d (err: %v)", len(inboxThreads), err)
	}
}
