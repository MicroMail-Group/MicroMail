package mail

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type ThreatFeedSource struct {
	Name   string
	URL    string
	IsHash bool
}

var DefaultThreatFeeds = []ThreatFeedSource{
	{Name: "openphish", URL: "https://openphish.com/feed.txt"},
	{Name: "urlhaus", URL: "https://urlhaus.abuse.ch/downloads/text_online/"},
	{Name: "phishing-db", URL: "https://raw.githubusercontent.com/Phishing-Database/Phishing.Database/master/phishing-links-ACTIVE.txt"},
	{Name: "malwarebazaar", URL: "https://bazaar.abuse.ch/export/txt/sha256/recent/", IsHash: true},
}

// BenignSharedHosts are major multi-tenant/cloud platforms where only full-URL
// matches should trigger threat-intel hits, not bare hostname matches.
var benignSharedHosts = map[string]bool{
	"github.com":              true,
	"raw.githubusercontent.com": true,
	"gitlab.com":              true,
	"bitbucket.org":           true,
	"google.com":              true,
	"docs.google.com":         true,
	"drive.google.com":        true,
	"sites.google.com":        true,
	"storage.googleapis.com":  true,
	"microsoft.com":           true,
	"onedrive.live.com":       true,
	"sharepoint.com":          true,
	"dropbox.com":             true,
	"amazonaws.com":           true,
	"s3.amazonaws.com":        true,
	"cloudfront.net":          true,
	"cloudflare.com":          true,
	"workers.dev":             true,
	"pages.dev":               true,
	"vercel.app":              true,
	"netlify.app":             true,
	"herokuapp.com":           true,
	"wixsite.com":             true,
	"weebly.com":              true,
	"blogspot.com":            true,
	"wordpress.com":           true,
}

var urlExtractRegex = regexp.MustCompile(`(?i)https?://[^\s<>"'()]+`)
var htmlAnchorRegex = regexp.MustCompile(`(?is)<a\b[^>]*\bhref\s*=\s*["']([^"']+)["'][^>]*>(.*?)</a>`)
var htmlTagStripRegex = regexp.MustCompile(`(?s)<[^>]*>`)

type ThreatIntelCache struct {
	mu            sync.RWMutex
	urls          map[string]string
	hosts         map[string]string
	malwareHashes map[string]string
	lastUpdated   time.Time
	cachePath     string
	feeds         []ThreatFeedSource
	httpClient    *http.Client
}

type threatIntelDiskSnapshot struct {
	UpdatedAt     int64             `json:"updated_at"`
	URLs          map[string]string `json:"urls"`
	Hosts         map[string]string `json:"hosts"`
	MalwareHashes map[string]string `json:"malware_hashes,omitempty"`
}

func NewThreatIntelCache(dataDir string, feeds ...ThreatFeedSource) *ThreatIntelCache {
	if len(feeds) == 0 {
		feeds = DefaultThreatFeeds
	}
	var cachePath string
	if strings.TrimSpace(dataDir) != "" {
		cachePath = filepath.Join(dataDir, "threat-intel-cache.json")
	}
	tic := &ThreatIntelCache{
		urls:          make(map[string]string),
		hosts:         make(map[string]string),
		malwareHashes: make(map[string]string),
		cachePath:     cachePath,
		feeds:         feeds,
		httpClient:    &http.Client{Timeout: 20 * time.Second},
	}
	tic.loadFromDisk()
	return tic
}

// StartSync runs an immediate background refresh (if stale) and then refreshes periodically.
func (c *ThreatIntelCache) StartSync(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 6 * time.Hour
	}
	go func() {
		if c.NeedsRefresh(interval) {
			c.Refresh(ctx)
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.Refresh(ctx)
			}
		}
	}()
}

func (c *ThreatIntelCache) NeedsRefresh(maxAge time.Duration) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.urls) == 0 && len(c.hosts) == 0 && len(c.malwareHashes) == 0 {
		return true
	}
	return time.Since(c.lastUpdated) > maxAge
}

func (c *ThreatIntelCache) Refresh(ctx context.Context) {
	newURLs := make(map[string]string)
	newHosts := make(map[string]string)
	newHashes := make(map[string]string)
	successFeeds := 0

	for _, feed := range c.feeds {
		if ctx.Err() != nil {
			break
		}
		count, err := c.fetchFeed(ctx, feed, newURLs, newHosts, newHashes)
		if err != nil {
			log.Printf("[ThreatIntel] Feed %s sync failed: %v", feed.Name, err)
			continue
		}
		successFeeds++
		log.Printf("[ThreatIntel] Synced %d entries from %s", count, feed.Name)
	}

	if successFeeds == 0 {
		return
	}

	c.mu.Lock()
	c.urls = newURLs
	c.hosts = newHosts
	c.malwareHashes = newHashes
	c.lastUpdated = time.Now()
	c.mu.Unlock()

	c.saveToDisk()
}

func (c *ThreatIntelCache) fetchFeed(ctx context.Context, feed ThreatFeedSource, urlsOut, hostsOut, hashesOut map[string]string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feed.URL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "MicroMail-ThreatIntel/1.0")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	// Cap feed read to 16 MB to prevent runaway memory usage.
	limited := io.LimitReader(resp.Body, 16*1024*1024)
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)

	count := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if feed.IsHash {
			h := strings.ToLower(line)
			if len(h) == 64 && isHexString(h) {
				if _, exists := hashesOut[h]; !exists {
					hashesOut[h] = feed.Name
				}
				count++
			}
			continue
		}
		normURL, host := normalizeThreatURL(line)
		if normURL == "" {
			continue
		}
		if _, exists := urlsOut[normURL]; !exists {
			urlsOut[normURL] = feed.Name
		}
		if host != "" && !benignSharedHosts[host] {
			if _, exists := hostsOut[host]; !exists {
				hostsOut[host] = feed.Name
			}
		}
		count++
	}
	if err := scanner.Err(); err != nil {
		return count, err
	}
	return count, nil
}

func (c *ThreatIntelCache) CheckEmail(bodyText, bodyHTML, sender string, headers map[string]string) []string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if len(c.urls) == 0 && len(c.hosts) == 0 {
		return nil
	}

	seen := make(map[string]bool)
	var hits []string
	addHit := func(hit string) {
		if !seen[hit] {
			seen[hit] = true
			hits = append(hits, hit)
		}
	}

	checkCandidateURL := func(raw string) {
		normURL, host := normalizeThreatURL(raw)
		if normURL != "" {
			if src, ok := c.urls[normURL]; ok {
				addHit(fmt.Sprintf("%s:url=%s", src, normURL))
				return
			}
		}
		if host != "" && !benignSharedHosts[host] {
			if src, ok := c.hosts[host]; ok {
				addHit(fmt.Sprintf("%s:host=%s", src, host))
			}
		}
	}

	for _, match := range urlExtractRegex.FindAllString(bodyText, 50) {
		checkCandidateURL(match)
	}
	for _, match := range urlExtractRegex.FindAllString(bodyHTML, 50) {
		checkCandidateURL(match)
	}

	checkEmailDomain := func(addr string) {
		dom := strings.ToLower(strings.TrimPrefix(extractDomain(addr), "www."))
		if dom != "" && !benignSharedHosts[dom] {
			if src, ok := c.hosts[dom]; ok {
				addHit(fmt.Sprintf("%s:sender-host=%s", src, dom))
			}
		}
	}
	checkEmailDomain(sender)
	if replyTo, ok := headers["Reply-To"]; ok {
		checkEmailDomain(replyTo)
	}

	return hits
}

// ExtractHTMLLinkSummary extracts compact "href|anchorText" entries for WASM inspection
// so backend hooks can detect deceptive link text vs. destination domain mismatches.
func ExtractHTMLLinkSummary(bodyHTML string) string {
	if strings.TrimSpace(bodyHTML) == "" {
		return ""
	}
	matches := htmlAnchorRegex.FindAllStringSubmatch(bodyHTML, 25)
	if len(matches) == 0 {
		return ""
	}
	var pairs []string
	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		href := strings.TrimSpace(m[1])
		if !strings.HasPrefix(strings.ToLower(href), "http://") && !strings.HasPrefix(strings.ToLower(href), "https://") {
			continue
		}
		text := strings.TrimSpace(htmlTagStripRegex.ReplaceAllString(m[2], " "))
		text = strings.Join(strings.Fields(text), " ")
		href = strings.ReplaceAll(href, "|", "%7C")
		text = strings.ReplaceAll(text, "|", " ")
		if len(text) > 120 {
			text = text[:120]
		}
		pairs = append(pairs, href+"|"+text)
	}
	return strings.Join(pairs, "\n")
}

func normalizeThreatURL(raw string) (string, string) {
	clean := strings.TrimSpace(raw)
	clean = strings.TrimRight(clean, ".,;:!?)]}>'\"")
	if clean == "" {
		return "", ""
	}
	if !strings.Contains(clean, "://") {
		clean = "http://" + clean
	}
	u, err := url.Parse(clean)
	if err != nil || u.Hostname() == "" {
		return "", ""
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	path := strings.TrimRight(u.EscapedPath(), "/")
	norm := strings.ToLower(u.Scheme) + "://" + host + path
	if u.RawQuery != "" {
		norm += "?" + u.RawQuery
	}
	return norm, host
}

func (c *ThreatIntelCache) loadFromDisk() {
	if c.cachePath == "" {
		return
	}
	data, err := os.ReadFile(c.cachePath)
	if err != nil {
		return
	}
	var snap threatIntelDiskSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if snap.URLs != nil {
		c.urls = snap.URLs
	}
	if snap.Hosts != nil {
		c.hosts = snap.Hosts
	}
	if snap.MalwareHashes != nil {
		c.malwareHashes = snap.MalwareHashes
	}
	if snap.UpdatedAt > 0 {
		c.lastUpdated = time.Unix(snap.UpdatedAt, 0)
	}
}

func (c *ThreatIntelCache) saveToDisk() {
	if c.cachePath == "" {
		return
	}
	c.mu.RLock()
	snap := threatIntelDiskSnapshot{
		UpdatedAt:     c.lastUpdated.Unix(),
		URLs:          c.urls,
		Hosts:         c.hosts,
		MalwareHashes: c.malwareHashes,
	}
	c.mu.RUnlock()

	data, err := json.Marshal(snap)
	if err != nil {
		return
	}
	_ = os.WriteFile(c.cachePath, data, 0600)
}

func (c *ThreatIntelCache) CheckAttachmentHashes(hashes []string) []string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if len(c.malwareHashes) == 0 {
		return nil
	}
	var hits []string
	for _, h := range hashes {
		norm := strings.ToLower(strings.TrimSpace(h))
		if norm == "" {
			continue
		}
		if src, ok := c.malwareHashes[norm]; ok {
			hits = append(hits, fmt.Sprintf("%s:sha256=%s", src, norm))
		}
	}
	return hits
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
