package mail

import "crypto/tls"

// HybridCurvePreferences prioritizes post-quantum + classical hybrid key exchange
// (ML-KEM-768/1024 combined with X25519/P-256/P-384) on TLS 1.3 connections,
// falling back to classical ECDHE curves for older peers.
var HybridCurvePreferences = []tls.CurveID{
	tls.X25519MLKEM768,
	tls.SecP256r1MLKEM768,
	tls.SecP384r1MLKEM1024,
	tls.X25519,
	tls.CurveP256,
	tls.CurveP384,
}

// StrongTLS12CipherSuites restricts TLS 1.2 fallback connections to AEAD suites with PFS.
var StrongTLS12CipherSuites = []uint16{
	tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
	tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
	tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
	tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
}

// NewHybridServerTLSConfig builds a TLS configuration for inbound SMTP/IMAPS
// with hybrid post-quantum key exchange enabled.
func NewHybridServerTLSConfig(certFile, keyFile string) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates:     []tls.Certificate{cert},
		MinVersion:       tls.VersionTLS12,
		CurvePreferences: HybridCurvePreferences,
		CipherSuites:     StrongTLS12CipherSuites,
	}, nil
}

// NewHybridClientTLSConfig builds a TLS configuration for outbound SMTP STARTTLS
// with hybrid post-quantum key exchange enabled.
func NewHybridClientTLSConfig(serverName string, insecureSkipVerify bool) *tls.Config {
	return &tls.Config{
		ServerName:         serverName,
		InsecureSkipVerify: insecureSkipVerify,
		MinVersion:         tls.VersionTLS12,
		CurvePreferences:   HybridCurvePreferences,
		CipherSuites:       StrongTLS12CipherSuites,
	}
}
