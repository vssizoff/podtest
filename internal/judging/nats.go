package judging

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
)

const (
	publisherInbox = "_INBOX.podtest.publisher"
	bootstrapInbox = "_INBOX.podtest.bootstrap"
)

func protectedQueue() bool { return os.Getenv("PODTEST_NATS_PROFILE") == "protected" }

func connectQueue(endpoint, ca, seed, inbox string, protected bool) (*nats.Conn, error) {
	opts := []nats.Option{nats.Timeout(5 * time.Second), nats.MaxReconnects(-1)}
	if !protected {
		return nats.Connect(endpoint, opts...)
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "tls" || u.Hostname() == "" || u.Port() == "" || u.User != nil || u.Path != "" ||
		u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(endpoint, ",?# \t\r\n") {
		return nil, errors.New("protected NATS requires a single tls://host:port URL without credentials")
	}
	if !filepath.IsAbs(ca) || !filepath.IsAbs(seed) {
		return nil, errors.New("protected NATS requires absolute CA and NKey seed paths")
	}
	pem, err := os.ReadFile(ca)
	if err != nil {
		return nil, errors.New("cannot read protected NATS CA")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, errors.New("invalid protected NATS CA")
	}
	key, err := nats.NkeyOptionFromSeed(seed)
	if err != nil {
		return nil, errors.New("cannot load protected NATS NKey seed")
	}
	opts = append(opts, key, nats.Secure(&tls.Config{RootCAs: roots, ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}),
		nats.TLSHandshakeFirst(), nats.CustomInboxPrefix(inbox))
	return nats.Connect(endpoint, opts...)
}

// BootstrapQueue provisions the durable queue without access to PostgreSQL.
// Its NKey is deliberately not read by the runtime publisher.
func BootstrapQueue(ctx context.Context, endpoint string) error {
	if !protectedQueue() {
		return errors.New("queue-bootstrap requires PODTEST_NATS_PROFILE=protected")
	}
	nc, err := connectQueue(endpoint, os.Getenv("PODTEST_NATS_CA"), os.Getenv("PODTEST_NATS_BOOTSTRAP_SEED"), bootstrapInbox, true)
	if err != nil {
		return err
	}
	defer nc.Close()
	js, err := nc.JetStream()
	if err != nil {
		return err
	}
	setup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return provisionStandardQueue(setup, js)
}
