package mail

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestThreatIntelCache_SyncAndCheckEmail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/openphish":
			_, _ = w.Write([]byte("# comment\nhttps://evil-login.example.com/auth\nhttps://github.com/evil-user/phish-repo\n"))
		case "/urlhaus":
			_, _ = w.Write([]byte("# urlhaus\nhttp://malware-drop.bad/payload.exe\n"))
		case "/malwarebazaar":
			_, _ = w.Write([]byte("# sha256\ne3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	cache := NewThreatIntelCache(dir,
		ThreatFeedSource{Name: "openphish", URL: srv.URL + "/openphish"},
		ThreatFeedSource{Name: "urlhaus", URL: srv.URL + "/urlhaus"},
		ThreatFeedSource{Name: "malwarebazaar", URL: srv.URL + "/malwarebazaar", IsHash: true},
	)

	cache.Refresh(context.Background())

	// Direct phishing host match
	hits := cache.CheckEmail("Please verify at https://evil-login.example.com/other", "", "alert@other.com", nil)
	if len(hits) != 1 || !strings.Contains(hits[0], "openphish:host=evil-login.example.com") {
		t.Fatalf("expected openphish host match, got %v", hits)
	}

	// Shared benign host should NOT match unrelated URLs on github.com
	benignHits := cache.CheckEmail("See https://github.com/MicroMail-Group/MicroMail", "", "dev@example.com", nil)
	if len(benignHits) != 0 {
		t.Fatalf("expected 0 hits for benign github repo, got %v", benignHits)
	}

	// Shared benign host SHOULD match exact malicious URL
	exactHits := cache.CheckEmail("", `<a href="https://github.com/evil-user/phish-repo">Click</a>`, "dev@example.com", nil)
	if len(exactHits) != 1 || !strings.Contains(exactHits[0], "openphish:url=") {
		t.Fatalf("expected exact URL match on shared host, got %v", exactHits)
	}

	// Disk persistence reload
	reloaded := NewThreatIntelCache(dir)
	reloadedHits := reloaded.CheckEmail("Download http://malware-drop.bad/payload.exe", "", "noreply@test.com", nil)
	if len(reloadedHits) != 1 || !strings.Contains(reloadedHits[0], "urlhaus:url=") {
		t.Fatalf("expected disk-cached urlhaus hit, got %v", reloadedHits)
	}

	hashHits := reloaded.CheckAttachmentHashes([]string{"E3B0C44298FC1C149AFBF4C8996FB92427AE41E4649B934CA495991B7852B855"})
	if len(hashHits) != 1 || !strings.Contains(hashHits[0], "malwarebazaar:sha256=") {
		t.Fatalf("expected malwarebazaar hash hit, got %v", hashHits)
	}
}

func TestExtractHTMLLinkSummary(t *testing.T) {
	html := `<p>Verify your <a href="https://evil-phish.example/login">https://paypal.com/signin</a> now.</p>`
	summary := ExtractHTMLLinkSummary(html)
	if !strings.Contains(summary, "https://evil-phish.example/login|https://paypal.com/signin") {
		t.Fatalf("unexpected link summary: %q", summary)
	}
}
