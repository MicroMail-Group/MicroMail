package store

import (
	"os"
	"testing"
)

func TestMultiDomainAndForwarders(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "micromail-domains-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	st, err := Open(tempDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	// 1. Seed primary domain
	primary, err := st.EnsurePrimaryDomain("primary.com", "default", "")
	if err != nil {
		t.Fatalf("EnsurePrimaryDomain failed: %v", err)
	}
	if !primary.IsPrimary || !st.IsLocalDomain("primary.com") {
		t.Fatalf("expected primary.com to be primary and local")
	}

	// 2. Add secondary domain
	sec, err := st.CreateDomain("second.org", "mail", "")
	if err != nil {
		t.Fatalf("CreateDomain failed: %v", err)
	}
	if sec.IsPrimary || !st.IsLocalDomain("second.org") {
		t.Fatalf("expected second.org to be non-primary and local")
	}

	// 3. Create accounts on both domains
	u1, err := st.CreateUser("alice@primary.com", "pass123", "Alice")
	if err != nil {
		t.Fatalf("CreateUser primary failed: %v", err)
	}
	u2, err := st.CreateUser("bob@second.org", "pass123", "Bob")
	if err != nil {
		t.Fatalf("CreateUser secondary failed: %v", err)
	}

	// Create a message for u2 so we can verify cascade delete
	if err := st.CreateMessage(&Message{
		UserID:     u2.ID,
		Folder:     "INBOX",
		Sender:     "sender@ext.com",
		Recipients: []string{"bob@second.org"},
		Subject:    "Hello Bob",
		BodyText:   "Test body",
		CreatedAt:  1000,
	}); err != nil {
		t.Fatalf("CreateMessage failed: %v", err)
	}

	// 4. Create & update forwarder on second.org
	fwd, err := st.CreateForwarder("sales@second.org", []string{"alice@primary.com", "ext@gmail.com"}, false, true)
	if err != nil {
		t.Fatalf("CreateForwarder failed: %v", err)
	}
	if fwd.SourceEmail != "sales@second.org" || len(fwd.Destinations) != 2 {
		t.Fatalf("unexpected forwarder: %+v", fwd)
	}

	// Reject wildcard catch-all forwarder
	if _, err := st.CreateForwarder("*@second.org", []string{"alice@primary.com"}, false, true); err == nil {
		t.Fatalf("expected wildcard forwarder to be rejected")
	}

	updatedFwd, err := st.UpdateForwarder(fwd.ID, "sales@second.org", []string{"alice@primary.com"}, true, false)
	if err != nil {
		t.Fatalf("UpdateForwarder failed: %v", err)
	}
	if !updatedFwd.KeepCopy || updatedFwd.Enabled || len(updatedFwd.Destinations) != 1 {
		t.Fatalf("unexpected updated forwarder: %+v", updatedFwd)
	}

	// 5. Verify domain stats
	domains, err := st.ListDomains()
	if err != nil || len(domains) != 2 {
		t.Fatalf("expected 2 domains, got %d (err: %v)", len(domains), err)
	}
	for _, d := range domains {
		if d.Domain == "second.org" {
			if d.UserCount != 1 || d.ForwarderCount != 1 || d.MessageCount != 1 {
				t.Fatalf("unexpected stats for second.org: %+v", d)
			}
		}
	}

	// 6. Primary domain cannot be deleted
	if _, err := st.DeleteDomainCascade(primary.ID, tempDir); err == nil {
		t.Fatalf("expected error deleting primary domain")
	}

	// 7. Cascade delete secondary domain removes u2, u2's messages, and second.org forwarders
	deletedName, err := st.DeleteDomainCascade(sec.ID, tempDir)
	if err != nil || deletedName != "second.org" {
		t.Fatalf("DeleteDomainCascade failed: %v", err)
	}
	if st.IsLocalDomain("second.org") {
		t.Fatalf("expected second.org to no longer be local")
	}
	if _, err := st.GetUserByEmail("bob@second.org"); err == nil {
		t.Fatalf("expected bob@second.org to be deleted")
	}
	if fwds, _ := st.ListForwarders("second.org"); len(fwds) != 0 {
		t.Fatalf("expected second.org forwarders to be deleted, got %d", len(fwds))
	}
	// Primary user must still exist
	if _, err := st.GetUserByID(u1.ID); err != nil {
		t.Fatalf("expected primary user u1 to remain: %v", err)
	}
}
