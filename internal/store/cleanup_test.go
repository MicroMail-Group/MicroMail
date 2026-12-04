package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"micromail/internal/pqc"
)

func TestBlobCleanupOnDeleteAndSharedReference(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "micromail-cleanup-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	st, err := Open(tempDir)
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	u1, err := st.CreateUser("alice@test.com", "pass", "Alice")
	if err != nil {
		t.Fatalf("CreateUser u1: %v", err)
	}
	u2, err := st.CreateUser("bob@test.com", "pass", "Bob")
	if err != nil {
		t.Fatalf("CreateUser u2: %v", err)
	}

	// Create blob files in blobs/2026/11/
	blobDir := filepath.Join(tempDir, "blobs", "2026", "11")
	if err := os.MkdirAll(blobDir, 0755); err != nil {
		t.Fatalf("mkdir blobs: %v", err)
	}
	rawRel := "2026/11/shared.eml"
	attRel := "2026/11/inline_logo.png"
	orphanRel := "2026/11/orphan_old.png"
	for _, p := range []string{rawRel, attRel, orphanRel} {
		if err := os.WriteFile(filepath.Join(tempDir, "blobs", filepath.FromSlash(p)), []byte("data"), 0644); err != nil {
			t.Fatalf("write blob %s: %v", p, err)
		}
	}

	// Two messages sharing rawRel and attRel (Sent + INBOX)
	m1 := &Message{
		UserID:      u1.ID,
		Folder:      "Sent",
		Sender:      u1.Email,
		Recipients:  []string{u2.Email},
		Subject:     "Shared",
		RawBlobPath: rawRel,
		Attachments: []AttachmentMeta{{Filename: "logo.png", ContentType: "image/png", Size: 4, Path: attRel}},
		CreatedAt:   time.Now().Unix(),
	}
	m2 := &Message{
		UserID:      u2.ID,
		Folder:      "INBOX",
		Sender:      u1.Email,
		Recipients:  []string{u2.Email},
		Subject:     "Shared",
		RawBlobPath: rawRel,
		Attachments: []AttachmentMeta{{Filename: "logo.png", ContentType: "image/png", Size: 4, Path: attRel}},
		CreatedAt:   time.Now().Unix(),
	}
	if err := st.CreateMessage(m1); err != nil {
		t.Fatalf("CreateMessage m1: %v", err)
	}
	if err := st.CreateMessage(m2); err != nil {
		t.Fatalf("CreateMessage m2: %v", err)
	}

	// 1. Deleting m1 must NOT delete shared blobs because m2 still references them
	if err := st.DeleteUserMessage(u1.ID, m1.ID); err != nil {
		t.Fatalf("DeleteUserMessage m1: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tempDir, "blobs", filepath.FromSlash(rawRel))); os.IsNotExist(err) {
		t.Fatalf("expected shared raw blob to still exist while m2 references it")
	}
	if _, err := os.Stat(filepath.Join(tempDir, "blobs", filepath.FromSlash(attRel))); os.IsNotExist(err) {
		t.Fatalf("expected shared attachment blob to still exist while m2 references it")
	}

	// 2. Deleting m2 MUST delete both shared blobs now that zero messages reference them
	if err := st.DeleteUserMessage(u2.ID, m2.ID); err != nil {
		t.Fatalf("DeleteUserMessage m2: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tempDir, "blobs", filepath.FromSlash(rawRel))); !os.IsNotExist(err) {
		t.Fatalf("expected raw blob to be removed after last referencing message deleted")
	}
	if _, err := os.Stat(filepath.Join(tempDir, "blobs", filepath.FromSlash(attRel))); !os.IsNotExist(err) {
		t.Fatalf("expected attachment blob to be removed after last referencing message deleted")
	}

	// 3. Stats should detect the 1 remaining orphaned file, and CleanupStorage should remove it + prune empty dir
	stats, err := st.GetStorageStats()
	if err != nil {
		t.Fatalf("GetStorageStats: %v", err)
	}
	if stats.OrphanedFileCount != 1 {
		t.Fatalf("expected 1 orphaned file, got %d", stats.OrphanedFileCount)
	}

	res, err := st.CleanupStorage(0)
	if err != nil {
		t.Fatalf("CleanupStorage: %v", err)
	}
	if res.RemovedOrphans != 1 || res.BlobsFileCount != 0 {
		t.Fatalf("unexpected cleanup result: %+v", res)
	}
	if _, err := os.Stat(blobDir); !os.IsNotExist(err) {
		t.Fatalf("expected empty year/month blob directory to be pruned")
	}

	// 4. Verify RepairMessageFormatting fixes existing RFC 2047 subjects & CSS/HTML snippets
	badMsg := &Message{
		UserID:    u1.ID,
		Folder:    "INBOX",
		Sender:    "welcome@company.com",
		Subject:   "=?utf-8?B?V2VsY29tZSwgU2VhbiBMb3BlciE=?=",
		Snippet:   "body { color: #333; margin: 0; } Hello&nbsp;Sean!",
		BodyHTML:  "<html><head><style>body { color: #333; margin: 0; }</style></head><body><p>Hello&nbsp;Sean!</p></body></html>",
		CreatedAt: time.Now().Unix(),
	}
	if err := st.CreateMessage(badMsg); err != nil {
		t.Fatalf("CreateMessage badMsg: %v", err)
	}
	if err := st.RepairMessageFormatting(); err != nil {
		t.Fatalf("RepairMessageFormatting: %v", err)
	}
	fixed, err := st.GetMessageByID(badMsg.ID)
	if err != nil {
		t.Fatalf("GetMessageByID: %v", err)
	}
	if fixed.Subject != "Welcome, Sean Loper!" {
		t.Fatalf("expected decoded Subject 'Welcome, Sean Loper!', got %q", fixed.Subject)
	}
	if fixed.Snippet != "Hello Sean!" {
		t.Fatalf("expected clean Snippet 'Hello Sean!', got %q", fixed.Snippet)
	}
	if fixed.BodyText != "Hello Sean!" {
		t.Fatalf("expected clean BodyText 'Hello Sean!', got %q", fixed.BodyText)
	}

	// 5. Verify hybrid PQC user data encryption (TOTP secrets, recovery codes, messages, templates)
	kr, err := pqc.LoadOrGenerateKeyring(tempDir)
	if err != nil {
		t.Fatalf("LoadOrGenerateKeyring: %v", err)
	}
	st.SetPQCKeyring(kr)

	if err := st.EnableUserTOTP(u1.ID, "JBSWY3DPEHPK3PXP", `["ABCD-1234","EFGH-5678"]`); err != nil {
		t.Fatalf("EnableUserTOTP: %v", err)
	}
	if _, err := st.CreateTemplate(u1.ID, "Welcome", "Welcome Subject", "Secret template body"); err != nil {
		t.Fatalf("CreateTemplate: %v", err)
	}
	if err := st.EncryptExistingUserData(); err != nil {
		t.Fatalf("EncryptExistingUserData: %v", err)
	}

	// Raw DB values must be encrypted with MMHYB1:
	var rawSecret, rawSubj, rawTplBody string
	_ = st.DB().QueryRow(`SELECT totp_secret FROM users WHERE id = ?`, u1.ID).Scan(&rawSecret)
	_ = st.DB().QueryRow(`SELECT subject FROM messages WHERE id = ?`, badMsg.ID).Scan(&rawSubj)
	_ = st.DB().QueryRow(`SELECT body FROM email_templates WHERE user_id = ?`, u1.ID).Scan(&rawTplBody)
	if !strings.HasPrefix(rawSecret, "MMHYB1:") || !strings.HasPrefix(rawSubj, "MMHYB1:") || !strings.HasPrefix(rawTplBody, "MMHYB1:") {
		t.Fatalf("expected MMHYB1: encrypted columns in SQLite, got secret=%q subj=%q tpl=%q", rawSecret, rawSubj, rawTplBody)
	}

	// Store reads must transparently decrypt
	uGot, err := st.GetUserByID(u1.ID)
	if err != nil || uGot.TOTPSecret != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("expected decrypted TOTP secret, got %q (err: %v)", uGot.TOTPSecret, err)
	}
	consumed, err := st.ValidateAndConsumeRecoveryCode(u1.ID, "ABCD-1234")
	if err != nil || !consumed {
		t.Fatalf("expected recovery code to validate & consume, got %v (err: %v)", consumed, err)
	}
	mGot, err := st.GetMessageByID(badMsg.ID)
	if err != nil || mGot.Subject != "Welcome, Sean Loper!" || mGot.BodyText != "Hello Sean!" {
		t.Fatalf("expected decrypted message, got %+v (err: %v)", mGot, err)
	}
	searchHits, err := st.SearchMessages(u1.ID, "Welcome", 10)
	if err != nil || len(searchHits) != 1 {
		t.Fatalf("expected SearchMessages to match encrypted message, got %d (err: %v)", len(searchHits), err)
	}
	tpls, err := st.ListTemplates(u1.ID)
	if err != nil || len(tpls) != 1 || tpls[0].Body != "Secret template body" {
		t.Fatalf("expected decrypted template, got %+v (err: %v)", tpls, err)
	}
}
