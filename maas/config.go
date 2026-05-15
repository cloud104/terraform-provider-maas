package maas

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"os"

	"github.com/canonical/gomaasclient/client"
)

type Config struct {
	APIKey                string
	APIURL                string
	APIVersion            string
	TLSCACertPath         string
	TLSInsecureSkipVerify bool
}

func (c *Config) Client() (*client.Client, error) {
	tr, err := c.transport()
	if err != nil {
		return nil, err
	}

	return client.GetClientWithTransport(c.APIURL, c.APIKey, c.APIVersion, newRetryingTransport(tr))
}

// transport returns the base http.RoundTripper before retry wrapping.
// When TLS settings are configured, the default transport is cloned and its
// TLSClientConfig is replaced (mirrors gomaasclient's GetTLSClient logic at
// client/client.go:14–27 — kept here so we can wrap retries above it).
func (c *Config) transport() (http.RoundTripper, error) {
	if !c.useTLS() {
		return http.DefaultTransport, nil
	}

	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.TLSInsecureSkipVerify {
		tlsConfig.InsecureSkipVerify = true
	}

	if c.TLSCACertPath != "" {
		caCert, err := os.ReadFile(c.TLSCACertPath)
		if err != nil {
			return nil, err
		}

		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(caCert)
		tlsConfig.RootCAs = pool
	}

	defaultTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("unexpected http.DefaultTransport type")
	}

	tr := defaultTransport.Clone()
	tr.TLSClientConfig = tlsConfig

	return tr, nil
}

func (c *Config) useTLS() bool {
	return c.TLSCACertPath != "" || c.TLSInsecureSkipVerify
}
