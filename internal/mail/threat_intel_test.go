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
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	cache := NewThreatIntelCache(dir,
		ThreatFeedSource{Name: "openphish", URL: srv.URL + "/openphish"},
		ThreatFeedSource{Name: "urlhaus", URL: srv.URL + "/urlhaus"},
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
}

func TestExtractHTMLLinkSummary(t *testing.T) {
	html := `<p>Verify your <a href="https://evil-phish.example/login">https://paypal.com/signin</a> now.</p>`
	summary := ExtractHTMLLinkSummary(html)
	if !strings.Contains(summary, "https://evil-phish.example/login|https://paypal.com/signin") {
		t.Fatalf("unexpected link summary: %q", summary)
	}
}
