package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"
)

func localAdminTLS(origin, dir string) (func(*tls.ClientHelloInfo) (*tls.Certificate, error), []byte, error) {
	endpoint, err := url.Parse(origin)
	if err != nil || endpoint.Hostname() == "" {
		return nil, nil, errors.New("expected a private admin HTTPS origin")
	}
	authority, err := loadLocalAuthority(dir)
	if err != nil {
		return nil, nil, err
	}
	signer, ok := authority.PrivateKey.(crypto.Signer)
	if !ok || !authority.Leaf.IsCA {
		return nil, nil, errors.New("invalid private admin certificate authority")
	}
	certificate, err := issueLocalCertificate(endpoint.Hostname(), authority.Leaf, signer)
	if err != nil {
		return nil, nil, err
	}
	root := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: authority.Certificate[0]})
	if err := os.WriteFile(filepath.Join(dir, "root.crt"), root, 0644); err != nil {
		return nil, nil, err
	}
	var mu sync.Mutex
	return func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		mu.Lock()
		defer mu.Unlock()
		if time.Until(certificate.Leaf.NotAfter) < 24*time.Hour {
			renewed, err := issueLocalCertificate(endpoint.Hostname(), authority.Leaf, signer)
			if err != nil {
				return nil, err
			}
			certificate = renewed
		}
		return certificate, nil
	}, root, nil
}

func loadLocalAuthority(dir string) (*tls.Certificate, error) {
	path := filepath.Join(dir, "authority.pem")
	certificate, err := tls.LoadX509KeyPair(path, path)
	if !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return nil, err
		}
		certificate.Leaf, err = x509.ParseCertificate(certificate.Certificate[0])
		return &certificate, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	authority, err := issueLocalCertificate("AgentTether private admin CA", nil, nil)
	if err != nil {
		return nil, err
	}
	key, err := x509.MarshalPKCS8PrivateKey(authority.PrivateKey)
	if err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(dir, "authority-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := pem.Encode(file, &pem.Block{Type: "CERTIFICATE", Bytes: authority.Certificate[0]}); err != nil {
		return nil, err
	}
	if err := pem.Encode(file, &pem.Block{Type: "PRIVATE KEY", Bytes: key}); err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	if err := os.Link(file.Name(), path); errors.Is(err, os.ErrExist) {
		return loadLocalAuthority(dir)
	} else if err != nil {
		return nil, err
	}
	return authority, nil
}

func issueLocalCertificate(name string, authority *x509.Certificate, signer crypto.Signer) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial.Add(serial, big.NewInt(1)),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     now.AddDate(1, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	if authority == nil {
		template.IsCA, template.BasicConstraintsValid = true, true
		template.KeyUsage = x509.KeyUsageCertSign
		template.NotAfter = now.AddDate(10, 0, 0)
		authority, signer = template, key
	} else {
		if !now.Before(authority.NotAfter) {
			return nil, errors.New("the private admin CA has expired")
		}
		if authority.NotAfter.Before(template.NotAfter) {
			template.NotAfter = authority.NotAfter
		}
		template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		if ip := net.ParseIP(name); ip != nil {
			template.IPAddresses = []net.IP{ip}
		} else {
			template.DNSNames = []string{name}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, authority, &key.PublicKey, signer)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}
