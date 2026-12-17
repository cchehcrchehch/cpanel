package agent

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"qdpanel/internal/execx"
)

type Site struct {
	Name         string `json:"name"`
	Domain       string `json:"domain"`
	Type         string `json:"type"` // static | proxy
	Root         string `json:"root"`
	Upstream     string `json:"upstream"`
	SSL          bool   `json:"ssl,omitempty"`
	ForceHTTPS   bool   `json:"forceHttps,omitempty"`
	CertNotAfter string `json:"certNotAfter,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
}

const sitesKey = "agent.sites"

var (
	siteNamePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)
	siteDomainPattern = regexp.MustCompile(`^[A-Za-z0-9*.-]+(\s+[A-Za-z0-9*.-]+)*$`)
	upstreamPattern   = regexp.MustCompile(`^https?://[A-Za-z0-9._~%:/?=&+-]+$`)
)

func (a *Agent) sites() []Site {
	list := []Site{}
	_ = a.store.Get(sitesKey, &list)
	return list
}

func (a *Agent) saveSites(list []Site) error {
	return a.store.Set(sitesKey, list)
}

func (a *Agent) listSites() (map[string]any, error) {
	list := a.sites()
	for i := range list {
		list[i].CertNotAfter = ""
		if list[i].SSL {
			if naive, ok := a.siteCertNotAfter(list[i].Name); ok {
				list[i].CertNotAfter = naive
			}
		}
	}
	return map[string]any{"items": list, "nginxAvailable": execx.Available("nginx")}, nil
}

func (a *Agent) siteConfPath(name string) string {
	return filepath.Join(a.cfg.DataDir, "nginx", "sites", name+".conf")
}

func (a *Agent) siteCertPaths(name string) (string, string) {
	dir := filepath.Join(a.cfg.DataDir, "nginx", "certs")
	return filepath.Join(dir, name+".crt"), filepath.Join(dir, name+".key")
}

func (a *Agent) siteCertNotAfter(name string) (string, bool) {
	crtPath, _ := a.siteCertPaths(name)
	b, err := os.ReadFile(crtPath)
	if err != nil {
		return "", false
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return "", false
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", false
	}
	return cert.NotAfter.Format("2006-01-02"), true
}

func selfSignedNames(domain string) ([]string, []net.IP) {
	var dns []string
	var ips []net.IP
	for _, f := range strings.Fields(domain) {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if ip := net.ParseIP(f); ip != nil {
			ips = append(ips, ip)
			continue
		}
		if f == "*" {
			continue
		}
		dns = append(dns, f)
	}
	if len(dns) == 0 && len(ips) == 0 {
		dns = []string{"localhost"}
	}
	return dns, ips
}

func generateSelfSignedCert(domain string) ([]byte, []byte, error) {
	dns, ips := selfSignedNames(domain)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, nil, err
	}
	cn := domain
	if len(dns) > 0 {
		cn = dns[0]
	} else if len(ips) > 0 {
		cn = ips[0].String()
	}
	now := time.Now()
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: cn, Organization: []string{"QdPanel Self-Signed"}},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(1, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     dns,
		IPAddresses:  ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, nil
}

func (a *Agent) ensureSiteCert(s Site) error {
	if !s.SSL {
		return nil
	}
	crtPath, keyPath := a.siteCertPaths(s.Name)
	if _, err := os.Stat(crtPath); err == nil {
		if _, err2 := os.Stat(keyPath); err2 == nil {
			return nil
		}
	}
	certPEM, keyPEM, err := generateSelfSignedCert(s.Domain)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(crtPath), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(crtPath, certPEM, 0644); err != nil {
		return err
	}
	if err := os.WriteFile(keyPath, keyPEM, 0600); err != nil {
		return err
	}
	return nil
}

func (a *Agent) saveSite(req Site) (map[string]any, error) {
	if !siteNamePattern.MatchString(req.Name) {
		return nil, badRequest("site name must match [a-z0-9][a-z0-9-]{0,30}")
	}
	if req.Domain == "" || !siteDomainPattern.MatchString(req.Domain) || len(req.Domain) > 255 {
		return nil, badRequest("invalid domain")
	}
	if req.Type == "" {
		req.Type = "proxy"
	}
	if req.ForceHTTPS {
		req.SSL = true
	}
	switch req.Type {
	case "proxy":
		if !upstreamPattern.MatchString(req.Upstream) {
			return nil, badRequest("upstream must be an http:// or https:// URL")
		}
	case "static":
		if req.Root == "" || !filepath.IsAbs(req.Root) || strings.ContainsAny(req.Root, "\"'\r\n\\") {
			return nil, badRequest("root must be an absolute path without quotes")
		}
	default:
		return nil, badRequest("site type must be static or proxy")
	}
	if strings.ContainsAny(a.cfg.DataDir, "\"'\r\n") {
		return nil, badRequest("data directory contains unsupported characters for nginx paths")
	}
	list := a.sites()
	oldSSL, oldDomain := false, ""
	found := false
	for i := range list {
		if list[i].Name == req.Name {
			oldSSL, oldDomain = list[i].SSL, list[i].Domain
		}
	}
	if req.SSL && (!oldSSL || oldDomain != req.Domain) {
		crtPath, keyPath := a.siteCertPaths(req.Name)
		_ = os.Remove(crtPath)
		_ = os.Remove(keyPath)
	}
	if err := a.ensureSiteCert(req); err != nil {
		return nil, err
	}
	crtPath, keyPath := a.siteCertPaths(req.Name)
	conf := renderSiteConf(req, crtPath, keyPath)
	confPath := a.siteConfPath(req.Name)
	if err := os.MkdirAll(filepath.Dir(confPath), 0700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(confPath, []byte(conf), 0644); err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Name == req.Name {
			req.CreatedAt = list[i].CreatedAt
			if req.CreatedAt == 0 {
				req.CreatedAt = time.Now().Unix()
			}
			list[i] = req
			found = true
			break
		}
	}
	if !found {
		req.CreatedAt = time.Now().Unix()
		list = append(list, req)
	}
	if err := a.saveSites(list); err != nil {
		return nil, err
	}
	reloaded, reloadMsg := reloadNginx()
	return map[string]any{"site": req, "configPath": confPath, "nginxReloaded": reloaded, "message": reloadMsg}, nil
}

func (a *Agent) siteConfig(name string) (map[string]any, error) {
	if !siteNamePattern.MatchString(name) {
		return nil, badRequest("invalid site name")
	}
	p := a.siteConfPath(name)
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, notFound("site %q not found", name)
		}
		return nil, err
	}
	return map[string]any{"name": name, "path": p, "config": string(data)}, nil
}

func (a *Agent) deleteSite(name string) (map[string]any, error) {
	if !siteNamePattern.MatchString(name) {
		return nil, badRequest("invalid site name")
	}
	list := a.sites()
	out := make([]Site, 0, len(list))
	found := false
	for _, s := range list {
		if s.Name == name {
			found = true
			continue
		}
		out = append(out, s)
	}
	if !found {
		return nil, notFound("site %q not found", name)
	}
	confPath := a.siteConfPath(name)
	if err := os.Remove(confPath); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	crtPath, keyPath := a.siteCertPaths(name)
	_ = os.Remove(crtPath)
	_ = os.Remove(keyPath)
	if err := a.saveSites(out); err != nil {
		return nil, err
	}
	reloaded, reloadMsg := reloadNginx()
	return map[string]any{"nginxReloaded": reloaded, "message": reloadMsg}, nil
}

func renderSiteConf(s Site, certPath, keyPath string) string {
	var b strings.Builder
	b.WriteString("# managed by QdPanel\n")
	if s.SSL && s.ForceHTTPS {
		fmt.Fprintf(&b, "server {\n    listen 80;\n    server_name %s;\n    return 301 https://$host$request_uri;\n}\n\n", s.Domain)
	}
	fmt.Fprintf(&b, "server {\n")
	if s.SSL && !s.ForceHTTPS {
		b.WriteString("    listen 80;\n")
	}
	if s.SSL {
		fmt.Fprintf(&b, "    listen 443 ssl;\n    ssl_certificate %s;\n    ssl_certificate_key %s;\n    ssl_protocols TLSv1.2 TLSv1.3;\n", certPath, keyPath)
	} else {
		b.WriteString("    listen 80;\n")
	}
	fmt.Fprintf(&b, "    server_name %s;\n", s.Domain)
	if s.Type == "static" {
		fmt.Fprintf(&b, "\n    root %s;\n    index index.html index.htm;\n\n    location / {\n        try_files $uri $uri/ =404;\n    }\n", s.Root)
	} else {
		fmt.Fprintf(&b, "\n    location / {\n        proxy_pass %s;\n        proxy_set_header Host $host;\n        proxy_set_header X-Real-IP $remote_addr;\n        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n        proxy_set_header X-Forwarded-Proto $scheme;\n    }\n", s.Upstream)
	}
	b.WriteString("}\n")
	return b.String()
}

func reloadNginx() (bool, string) {
	if !execx.Available("nginx") {
		return false, "config saved; nginx is not installed on this host"
	}
	out, err := execx.Run(15*time.Second, "", "nginx", "-s", "reload")
	if err != nil {
		return false, "config saved; nginx reload failed: " + err.Error()
	}
	if out != "" {
		return true, out
	}
	return true, "nginx reloaded"
}
