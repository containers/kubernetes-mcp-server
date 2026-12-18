package tlsutil

import (
	"crypto/x509"
	"fmt"
	"os"
)

// LoadRootCAs combines system roots with PEM data and certificate files.
// Each supplied source must be readable and contain at least one certificate.
func LoadRootCAs(data []byte, files ...string) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}

	if len(data) > 0 && !pool.AppendCertsFromPEM(data) {
		return nil, fmt.Errorf("invalid CA data")
	}

	for _, file := range files {
		pem, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read CA file: %w", err)
		}

		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("invalid CA file %q", file)
		}
	}

	return pool, nil
}
