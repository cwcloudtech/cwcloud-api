package pubsub

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"os"

	"cwcloud-api/internal/py"
)

// tlsConfig trusts the authorities of the system, and the one of the variable (a PEM
// file in base64) when it's set: the managed brokers often have their own.
func tlsConfig(caVariable string) (*tls.Config, error) {
	c := &tls.Config{MinVersion: tls.VersionTLS12}
	ca := os.Getenv(caVariable)
	if !py.IsEnabled(ca) {
		return c, nil
	}
	pem, err := base64.StdEncoding.DecodeString(notBase64.ReplaceAllString(ca, ""))
	if err != nil {
		return nil, fmt.Errorf("%s isn't valid", caVariable)
	}
	if c.RootCAs, err = x509.SystemCertPool(); err != nil {
		c.RootCAs = x509.NewCertPool()
	}
	if !c.RootCAs.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s has no certificate", caVariable)
	}
	return c, nil
}
