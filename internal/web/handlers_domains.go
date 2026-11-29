package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"micromail/internal/store"
)

func (h *SetupHandlers) requireAdmin(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	user := getUserFromContext(r)
	if user == nil || !user.IsAdmin {
		http.Error(w, "Admin privileges required", http.StatusForbidden)
		return nil, false
	}
	return user, true
}

type DomainResponse struct {
	*store.Domain
	DKIMDNSName   string `json:"dkim_dns_name,omitempty"`
	DKIMDNSRecord string `json:"dkim_dns_record,omitempty"`
}

func (h *SetupHandlers) ListDomains(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	// Ensure primary domain is seeded if configured
	if h.cfg.MailDomain != "" && h.cfg.MailDomain != "localhost" {
		_, _ = h.store.EnsurePrimaryDomain(h.cfg.MailDomain, h.cfg.DKIMSelector, h.cfg.DKIMPrivateKeyPath)
	}

	domains, err := h.store.ListDomains()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	res := make([]DomainResponse, 0, len(domains))
	for _, d := range domains {
		item := DomainResponse{Domain: d}
		if h.dkimReg != nil {
			if mgr, err := h.dkimReg.GetOrLoad(d.Domain, d.DKIMSelector, d.DKIMKeyPath); err == nil && mgr != nil {
				item.DKIMDNSName = fmt.Sprintf("%s._domainkey.%s", mgr.Selector, d.Domain)
				item.DKIMDNSRecord = mgr.DNSRecord
			}
		} else if h.dkimMgr != nil && strings.EqualFold(h.dkimMgr.Domain, d.Domain) {
			item.DKIMDNSName = fmt.Sprintf("%s._domainkey.%s", h.dkimMgr.Selector, d.Domain)
			item.DKIMDNSRecord = h.dkimMgr.DNSRecord
		}
		res = append(res, item)
	}

	writeJSON(w, http.StatusOK, res)
}

type CreateDomainRequest struct {
	Domain       string `json:"domain"`
	DKIMSelector string `json:"dkim_selector"`
}

func (h *SetupHandlers) CreateDomain(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	var req CreateDomainRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}

	dom := strings.ToLower(strings.TrimSpace(req.Domain))
	if dom == "" || !strings.Contains(dom, ".") || strings.ContainsAny(dom, " @/\\") {
		http.Error(w, "Please enter a valid domain name (e.g. example.com)", http.StatusBadRequest)
		return
	}

	selector := strings.TrimSpace(req.DKIMSelector)
	if selector == "" {
		selector = h.cfg.DKIMSelector
		if selector == "" {
			selector = "default"
		}
	}

	keyPath := filepath.Join(h.cfg.DataDir, "dkim", dom+".private.pem")
	var dnsName, dnsRecord string
	if h.dkimReg != nil {
		mgr, err := h.dkimReg.GetOrLoad(dom, selector, keyPath)
		if err != nil {
			http.Error(w, "Failed to generate DKIM key: "+err.Error(), http.StatusInternalServerError)
			return
		}
		dnsName = fmt.Sprintf("%s._domainkey.%s", mgr.Selector, dom)
		dnsRecord = mgr.DNSRecord
	}

	created, err := h.store.CreateDomain(dom, selector, keyPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	writeJSON(w, http.StatusOK, DomainResponse{
		Domain:        created,
		DKIMDNSName:   dnsName,
		DKIMDNSRecord: dnsRecord,
	})
}

func (h *SetupHandlers) DeleteDomain(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	id := r.PathValue("id")
	deletedDom, err := h.store.DeleteDomainCascade(id, h.cfg.DataDir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if h.dkimReg != nil && deletedDom != "" {
		h.dkimReg.Remove(deletedDom)
	}

	writeJSON(w, http.StatusOK, map[string]any{"success": true, "domain": deletedDom})
}

// Forwarders Management (Admin-Only)

func (h *SetupHandlers) ListForwarders(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	domainFilter := r.URL.Query().Get("domain")
	fwds, err := h.store.ListForwarders(domainFilter)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if fwds == nil {
		fwds = []*store.Forwarder{}
	}
	writeJSON(w, http.StatusOK, fwds)
}

type UpsertForwarderRequest struct {
	SourceEmail  string   `json:"source_email"`
	Destinations []string `json:"destinations"`
	KeepCopy     bool     `json:"keep_copy"`
	Enabled      *bool    `json:"enabled"`
}

func (h *SetupHandlers) CreateForwarder(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	var req UpsertForwarderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}

	src := strings.ToLower(strings.TrimSpace(req.SourceEmail))
	parts := strings.SplitN(src, "@", 2)
	if len(parts) != 2 || parts[0] == "" || parts[0] == "*" || parts[1] == "" {
		http.Error(w, "Forwarder source must be a specific email address (e.g. sales@domain.com)", http.StatusBadRequest)
		return
	}

	if !strings.EqualFold(parts[1], h.cfg.MailDomain) && !h.store.IsLocalDomain(parts[1]) {
		http.Error(w, fmt.Sprintf("Domain %q is not registered on this server", parts[1]), http.StatusBadRequest)
		return
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	fwd, err := h.store.CreateForwarder(src, req.Destinations, req.KeepCopy, enabled)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	writeJSON(w, http.StatusOK, fwd)
}

func (h *SetupHandlers) UpdateForwarder(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	id := r.PathValue("id")
	var req UpsertForwarderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}

	src := strings.ToLower(strings.TrimSpace(req.SourceEmail))
	parts := strings.SplitN(src, "@", 2)
	if len(parts) != 2 || parts[0] == "" || parts[0] == "*" || parts[1] == "" {
		http.Error(w, "Forwarder source must be a specific email address (e.g. sales@domain.com)", http.StatusBadRequest)
		return
	}

	if !strings.EqualFold(parts[1], h.cfg.MailDomain) && !h.store.IsLocalDomain(parts[1]) {
		http.Error(w, fmt.Sprintf("Domain %q is not registered on this server", parts[1]), http.StatusBadRequest)
		return
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	fwd, err := h.store.UpdateForwarder(id, src, req.Destinations, req.KeepCopy, enabled)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	writeJSON(w, http.StatusOK, fwd)
}

func (h *SetupHandlers) DeleteForwarder(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	id := r.PathValue("id")
	if err := h.store.DeleteForwarder(id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}

// Storage Stats & Cleanup (Admin-Only)

func (h *SetupHandlers) GetStorageStats(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	stats, err := h.store.GetStorageStats()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

type StorageCleanupRequest struct {
	PurgeOlderThanDays int `json:"purge_older_than_days"`
}

func (h *SetupHandlers) CleanupStorage(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	var req StorageCleanupRequest
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	res, err := h.store.CleanupStorage(req.PurgeOlderThanDays)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
