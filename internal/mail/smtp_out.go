package mail

import (
	"bytes"
	"crypto"
	"encoding/base64"
	"fmt"
	"log"
	"net"
	"net/smtp"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/emersion/go-msgauth/dkim"
	"github.com/google/uuid"
	"micromail/internal/config"
	"micromail/internal/pqc"
	"micromail/internal/store"
)

type OutboundAttachment struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	DataBase64  string `json:"data_base64"`
}

type OutboundQueue struct {
	cfg        *config.Config
	store      *store.Store
	dkimMgr    *DKIMManager
	dkimReg    *DKIMRegistry
	pqcKeyring *pqc.Keyring
}

func NewOutboundQueue(cfg *config.Config, s *store.Store, dkimMgr *DKIMManager) *OutboundQueue {
	return &OutboundQueue{
		cfg:     cfg,
		store:   s,
		dkimMgr: dkimMgr,
	}
}

func (q *OutboundQueue) SetDKIMRegistry(reg *DKIMRegistry) {
	q.dkimReg = reg
}

func (q *OutboundQueue) SetPQCKeyring(kr *pqc.Keyring) {
	q.pqcKeyring = kr
}

func extractDomain(addr string) string {
	clean := strings.TrimSpace(strings.Trim(addr, "<>"))
	if idx := strings.LastIndex(clean, "@"); idx != -1 && idx < len(clean)-1 {
		return strings.ToLower(strings.TrimSpace(clean[idx+1:]))
	}
	return ""
}

func (q *OutboundQueue) isLocalDomain(domain string) bool {
	d := strings.ToLower(strings.TrimSpace(domain))
	if d == "" {
		return false
	}
	if q.cfg.MailDomain != "" && d == strings.ToLower(strings.TrimSpace(q.cfg.MailDomain)) {
		return true
	}
	if q.store != nil && q.store.IsLocalDomain(d) {
		return true
	}
	return false
}

func (q *OutboundQueue) SignDKIM(rawMIME []byte) ([]byte, error) {
	return q.SignDKIMForDomain(q.cfg.MailDomain, rawMIME)
}

func (q *OutboundQueue) SignDKIMForDomain(domain string, rawMIME []byte) ([]byte, error) {
	mgr := q.dkimMgr
	if q.dkimReg != nil {
		if domMgr := q.dkimReg.Get(domain); domMgr != nil {
			mgr = domMgr
		}
	}
	if mgr == nil || mgr.PrivateKey == nil {
		return rawMIME, nil
	}

	signDomain := mgr.Domain
	if signDomain == "" {
		signDomain = domain
	}
	if signDomain == "" {
		signDomain = q.cfg.MailDomain
	}
	selector := mgr.Selector
	if selector == "" {
		selector = q.cfg.DKIMSelector
	}

	options := &dkim.SignOptions{
		Domain:   signDomain,
		Selector: selector,
		Signer:   mgr.PrivateKey,
		Hash:     crypto.SHA256,
		HeaderKeys: []string{
			"From", "To", "Subject", "Date", "Message-ID",
		},
	}

	var signed bytes.Buffer
	err := dkim.Sign(&signed, bytes.NewReader(rawMIME), options)
	if err != nil {
		return nil, fmt.Errorf("failed to sign DKIM: %w", err)
	}

	result := signed.Bytes()
	if q.pqcKeyring != nil {
		if pqcSig, sigErr := q.pqcKeyring.Sign(rawMIME); sigErr == nil {
			headerLine := fmt.Sprintf("X-MicroMail-PQC-Sig: alg=ed25519-mldsa65; sig=%s\r\n", pqcSig)
			result = append([]byte(headerLine), result...)
		}
	}

	return result, nil
}

func (q *OutboundQueue) EnqueueAndSend(user *store.User, from string, recipients []string, rawMIME []byte, threadID ...string) error {
	senderDomain := extractDomain(from)
	if senderDomain == "" {
		senderDomain = q.cfg.MailDomain
	}

	// Sign with DKIM for the sender's domain
	signedData, err := q.SignDKIMForDomain(senderDomain, rawMIME)
	if err != nil {
		log.Printf("[Outbound] DKIM signing error: %v, sending unsigned", err)
		signedData = rawMIME
	}

	var tid string
	if len(threadID) > 0 {
		tid = threadID[0]
	}

	// Save copy to user's Sent folder (hybrid encrypted at rest when keyring is active)
	parsed, _ := ParseMIMEWithKeyring(signedData, q.cfg.DataDir, q.pqcKeyring)
	blobPath, _ := SaveRawEmailBlobEncrypted(q.cfg.DataDir, signedData, q.pqcKeyring)

	sentMsg := &store.Message{
		UserID:          user.ID,
		Folder:          "Sent",
		ThreadID:        tid,
		MessageIDHeader: parsed.MessageIDHeader,
		InReplyTo:       parsed.InReplyTo,
		Sender:          from,
		Recipients:      recipients,
		Subject:         parsed.Subject,
		Snippet:         parsed.Snippet,
		BodyText:        parsed.BodyText,
		BodyHTML:        parsed.BodyHTML,
		RawBlobPath:     blobPath,
		IsRead:          true,
		CreatedAt:       time.Now().Unix(),
	}
	_ = q.store.CreateMessage(sentMsg)

	// Expand any local forwarders in recipients (deduplicated)
	expandedRecipients := q.expandLocalForwarders(recipients)

	// Group expanded recipients by domain
	domainMap := make(map[string][]string)
	for _, rcpt := range expandedRecipients {
		parts := strings.Split(rcpt, "@")
		if len(parts) == 2 {
			domain := strings.ToLower(parts[1])
			domainMap[domain] = append(domainMap[domain], rcpt)
		}
	}

	var localAtts []store.AttachmentMeta
	for _, a := range parsed.Attachments {
		localAtts = append(localAtts, store.AttachmentMeta{
			Filename:    a.Filename,
			ContentType: a.ContentType,
			Size:        a.Size,
			Path:        a.Path,
			ContentID:   a.ContentID,
		})
	}

	// Deliver to each domain
	for domain, domainRcpts := range domainMap {
		// If domain is a local domain, deliver locally
		if q.isLocalDomain(domain) {
			for _, localRcpt := range domainRcpts {
				localUser, err := q.store.GetUserByEmail(localRcpt)
				if err == nil && localUser != nil {
					inboxMsg := &store.Message{
						UserID:          localUser.ID,
						Folder:          "INBOX",
						ThreadID:        tid,
						MessageIDHeader: parsed.MessageIDHeader,
						InReplyTo:       parsed.InReplyTo,
						Sender:          from,
						Recipients:      recipients,
						Subject:         parsed.Subject,
						Snippet:         parsed.Snippet,
						BodyText:        parsed.BodyText,
						BodyHTML:        parsed.BodyHTML,
						RawBlobPath:     blobPath,
						Attachments:     localAtts,
						IsRead:          false,
						CreatedAt:       time.Now().Unix(),
					}
					_ = q.store.CreateMessage(inboxMsg)
				}
			}
			continue
		}

		// Remote delivery via MX
		go func(dom string, rcpts []string, data []byte) {
			if err := q.deliverToDomain(dom, from, rcpts, data); err != nil {
				log.Printf("[Outbound] Delivery to %s failed: %v", dom, err)
			} else {
				log.Printf("[Outbound] Successfully delivered email to %s for %v", dom, rcpts)
			}
		}(domain, domainRcpts, signedData)
	}

	return nil
}

func (q *OutboundQueue) expandLocalForwarders(recipients []string) []string {
	if q.store == nil {
		return recipients
	}
	seen := make(map[string]bool)
	var out []string
	add := func(addr string) {
		clean := strings.ToLower(strings.TrimSpace(strings.Trim(addr, "<>")))
		if clean == "" || seen[clean] {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}

	for _, rcpt := range recipients {
		dom := extractDomain(rcpt)
		if q.isLocalDomain(dom) {
			if fwd, err := q.store.GetForwarderBySource(rcpt); err == nil && fwd != nil && fwd.Enabled {
				for _, dest := range fwd.Destinations {
					add(dest)
				}
				if fwd.KeepCopy {
					add(rcpt)
				}
				continue
			}
		}
		add(rcpt)
	}
	return out
}

// ForwardRaw relays an inbound message to external forwarder destinations.
// It prepends a loop-prevention header and uses a local envelope sender on fromDomain
// so SPF checks pass on external providers.
func (q *OutboundQueue) ForwardRaw(fromDomain, originalFor string, externalRecipients []string, rawMIME []byte) {
	if len(externalRecipients) == 0 {
		return
	}

	dom := strings.ToLower(strings.TrimSpace(fromDomain))
	if dom == "" {
		dom = q.cfg.MailDomain
	}
	envelopeFrom := "postmaster@" + dom

	// Prepend loop-prevention header
	forwardedMIME := append([]byte(fmt.Sprintf("X-MicroMail-Forwarded-For: %s\r\n", originalFor)), rawMIME...)
	if signed, err := q.SignDKIMForDomain(dom, forwardedMIME); err == nil {
		forwardedMIME = signed
	}

	domainMap := make(map[string][]string)
	for _, rcpt := range externalRecipients {
		if d := extractDomain(rcpt); d != "" {
			domainMap[d] = append(domainMap[d], rcpt)
		}
	}

	for destDom, rcpts := range domainMap {
		go func(d string, r []string, data []byte) {
			if err := q.deliverToDomain(d, envelopeFrom, r, data); err != nil {
				log.Printf("[Forwarder] External forward to %s (%v) failed: %v", d, r, err)
			} else {
				log.Printf("[Forwarder] Forwarded mail for %s to %v", originalFor, r)
			}
		}(destDom, rcpts, forwardedMIME)
	}
}

func (q *OutboundQueue) deliverToDomain(domain, from string, recipients []string, data []byte) error {
	mxs, err := net.LookupMX(domain)
	if err != nil || len(mxs) == 0 {
		return fmt.Errorf("no MX records found for %s: %w", domain, err)
	}

	// Sort MX by preference
	sort.Slice(mxs, func(i, j int) bool {
		return mxs[i].Pref < mxs[j].Pref
	})

	var lastErr error
	for _, mx := range mxs {
		host := strings.TrimSuffix(mx.Host, ".")
		addr := net.JoinHostPort(host, "25")

		conn, err := net.DialTimeout("tcp", addr, 15*time.Second)
		if err != nil {
			lastErr = err
			continue
		}

		client, err := smtp.NewClient(conn, host)
		if err != nil {
			conn.Close()
			lastErr = err
			continue
		}

		// Try STARTTLS with hybrid post-quantum + classical key exchange
		if ok, _ := client.Extension("STARTTLS"); ok {
			tlsConfig := NewHybridClientTLSConfig(host, false)
			if err := client.StartTLS(tlsConfig); err != nil {
				log.Printf("[Outbound] STARTTLS failed with %s: %v, continuing plain", host, err)
			}
		}

		if err := client.Mail(from); err != nil {
			client.Close()
			lastErr = err
			continue
		}

		hasValidRcpt := false
		for _, rcpt := range recipients {
			if err := client.Rcpt(rcpt); err == nil {
				hasValidRcpt = true
			}
		}

		if !hasValidRcpt {
			client.Close()
			lastErr = fmt.Errorf("all recipients rejected by %s", host)
			continue
		}

		w, err := client.Data()
		if err != nil {
			client.Close()
			lastErr = err
			continue
		}

		_, err = w.Write(data)
		if err != nil {
			w.Close()
			client.Close()
			lastErr = err
			continue
		}
		_ = w.Close()
		_ = client.Quit()
		return nil
	}

	return fmt.Errorf("failed delivering to all MX servers for %s: %w", domain, lastErr)
}

func (q *OutboundQueue) ComposeAndSend(user *store.User, to []string, cc []string, subject, bodyText, bodyHTML string, attachments []OutboundAttachment, replyContext ...string) (*store.Message, error) {
	from := user.Email
	if !strings.Contains(from, "@") {
		from = fmt.Sprintf("%s@%s", user.Email, q.cfg.MailDomain)
	}

	var inReplyTo, threadID string
	if len(replyContext) > 0 {
		inReplyTo = replyContext[0]
	}
	if len(replyContext) > 1 {
		threadID = replyContext[1]
	}

	senderDomain := extractDomain(from)
	if senderDomain == "" {
		senderDomain = q.cfg.MailDomain
	}

	dateStr := time.Now().UTC().Format(time.RFC1123Z)
	messageID := fmt.Sprintf("<%d.%s@%s>", time.Now().UnixNano(), user.ID, senderDomain)

	var b bytes.Buffer
	b.WriteString(fmt.Sprintf("From: %s\r\n", from))
	b.WriteString(fmt.Sprintf("To: %s\r\n", strings.Join(to, ", ")))
	if len(cc) > 0 {
		b.WriteString(fmt.Sprintf("Cc: %s\r\n", strings.Join(cc, ", ")))
	}
	b.WriteString(fmt.Sprintf("Subject: %s\r\n", subject))
	b.WriteString(fmt.Sprintf("Date: %s\r\n", dateStr))
	b.WriteString(fmt.Sprintf("Message-ID: %s\r\n", messageID))
	if inReplyTo != "" {
		cleanRef := strings.Trim(inReplyTo, "<>")
		b.WriteString(fmt.Sprintf("In-Reply-To: <%s>\r\n", cleanRef))
		b.WriteString(fmt.Sprintf("References: <%s>\r\n", cleanRef))
	}
	b.WriteString("MIME-Version: 1.0\r\n")

	var savedAttachments []store.AttachmentMeta

	if len(attachments) > 0 {
		mixedBoundary := fmt.Sprintf("mixed_%d", time.Now().UnixNano())
		b.WriteString(fmt.Sprintf("Content-Type: multipart/mixed; boundary=\"%s\"\r\n\r\n", mixedBoundary))

		// 1. Body part
		b.WriteString(fmt.Sprintf("--%s\r\n", mixedBoundary))
		if bodyHTML != "" {
			altBoundary := fmt.Sprintf("alt_%d", time.Now().UnixNano())
			b.WriteString(fmt.Sprintf("Content-Type: multipart/alternative; boundary=\"%s\"\r\n\r\n", altBoundary))
			b.WriteString(fmt.Sprintf("--%s\r\n", altBoundary))
			b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
			b.WriteString(bodyText)
			b.WriteString(fmt.Sprintf("\r\n--%s\r\n", altBoundary))
			b.WriteString("Content-Type: text/html; charset=UTF-8\r\n\r\n")
			b.WriteString(bodyHTML)
			b.WriteString(fmt.Sprintf("\r\n--%s--\r\n", altBoundary))
		} else {
			b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
			b.WriteString(bodyText)
			b.WriteString("\r\n")
		}

		// 2. Attachment parts
		now := time.Now()
		relDir := filepath.Join(fmt.Sprintf("%04d", now.Year()), fmt.Sprintf("%02d", int(now.Month())))
		absDir := filepath.Join(q.cfg.DataDir, "blobs", relDir)
		_ = os.MkdirAll(absDir, 0755)

		for _, att := range attachments {
			fileBytes, err := base64.StdEncoding.DecodeString(att.DataBase64)
			if err != nil {
				continue
			}

			attFilename := fmt.Sprintf("%s_%s", uuid.New().String(), filepath.Base(att.Filename))
			absAttPath := filepath.Join(absDir, attFilename)
			_ = os.WriteFile(absAttPath, fileBytes, 0644)

			relPath := filepath.Join(relDir, attFilename)
			cType := att.ContentType
			if cType == "" {
				cType = "application/octet-stream"
			}

			savedAttachments = append(savedAttachments, store.AttachmentMeta{
				Filename:    att.Filename,
				ContentType: cType,
				Size:        int64(len(fileBytes)),
				Path:        relPath,
			})

			b.WriteString(fmt.Sprintf("--%s\r\n", mixedBoundary))
			b.WriteString(fmt.Sprintf("Content-Type: %s; name=\"%s\"\r\n", cType, att.Filename))
			b.WriteString(fmt.Sprintf("Content-Disposition: attachment; filename=\"%s\"\r\n", att.Filename))
			b.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")

			// Wrap base64 to 76 chars
			b64Str := att.DataBase64
			for len(b64Str) > 76 {
				b.WriteString(b64Str[:76] + "\r\n")
				b64Str = b64Str[76:]
			}
			if len(b64Str) > 0 {
				b.WriteString(b64Str + "\r\n")
			}
		}

		b.WriteString(fmt.Sprintf("--%s--\r\n", mixedBoundary))
	} else {
		// Single body without attachments
		boundary := fmt.Sprintf("micromail_%d", time.Now().UnixNano())
		if bodyHTML != "" {
			b.WriteString(fmt.Sprintf("Content-Type: multipart/alternative; boundary=\"%s\"\r\n\r\n", boundary))
			b.WriteString(fmt.Sprintf("--%s\r\n", boundary))
			b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
			b.WriteString(bodyText)
			b.WriteString(fmt.Sprintf("\r\n--%s\r\n", boundary))
			b.WriteString("Content-Type: text/html; charset=UTF-8\r\n\r\n")
			b.WriteString(bodyHTML)
			b.WriteString(fmt.Sprintf("\r\n--%s--\r\n", boundary))
		} else {
			b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
			b.WriteString(bodyText)
		}
	}

	raw := b.Bytes()

	allRecipients := append([]string{}, to...)
	allRecipients = append(allRecipients, cc...)

	if err := q.EnqueueAndSend(user, from, allRecipients, raw, threadID); err != nil {
		return nil, err
	}

	snippet := strings.Join(strings.Fields(bodyText), " ")
	if len(snippet) > 160 {
		snippet = snippet[:157] + "..."
	}

	msg := &store.Message{
		UserID:          user.ID,
		Folder:          "Sent",
		MessageIDHeader: messageID,
		Sender:          from,
		Recipients:      allRecipients,
		Subject:         subject,
		Snippet:         snippet,
		BodyText:        bodyText,
		BodyHTML:        bodyHTML,
		Attachments:     savedAttachments,
		IsRead:          true,
		CreatedAt:       time.Now().Unix(),
	}

	return msg, nil
}
