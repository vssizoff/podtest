package judging

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
)

func TestSharedQueueUpgrade(t *testing.T) {
	if os.Getenv("PODTEST_PROTECTED_ACCEPTANCE") != "1" {
		t.Skip("requires a disposable rootless Podman broker")
	}
	container := strings.TrimSpace(commandOK(t, "podman", "run", "-d", "-p", "127.0.0.1::4222",
		"docker.io/library/nats:2.11.8-alpine", "-js"))
	t.Cleanup(func() { commandOK(t, "podman", "rm", "-fv", container) })
	addr := strings.TrimSpace(commandOK(t, "podman", "port", container, "4222"))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	nc, err := nats.Connect("nats://"+addr, nats.Timeout(time.Second), nats.RetryOnFailedConnect(true), nats.ReconnectWait(100*time.Millisecond))
	must(err)
	defer nc.Close()
	must(nc.FlushWithContext(ctx))
	js, err := nc.JetStream(nats.Context(ctx))
	must(err)
	_, err = js.AddStream(&nats.StreamConfig{Name: jobStream, Subjects: []string{Subject, legacyLuaSubject}, Retention: nats.WorkQueuePolicy, Storage: nats.FileStorage})
	must(err)
	must(provisionConsumer(ctx, js, jobConsumer, Subject))
	must(provisionConsumer(ctx, js, legacyLuaConsumer, legacyLuaSubject))
	_, err = js.Publish(Subject, []byte("standard backlog"))
	must(err)
	_, err = js.Publish(legacyLuaSubject, []byte("legacy Lua backlog"))
	must(err)
	before, err := js.ConsumerInfo(jobStream, jobConsumer)
	must(err)
	legacy, err := js.PullSubscribe(legacyLuaSubject, legacyLuaConsumer, nats.Bind(jobStream, legacyLuaConsumer))
	must(err)
	rejectUpgrade := func() {
		t.Helper()
		if err := provisionStandardQueue(ctx, js); err == nil || !strings.Contains(err.Error(), "legacy Lua queue contains messages") {
			t.Fatalf("upgrade with Lua backlog returned %v", err)
		}
	}
	rejectUpgrade()
	messages, err := legacy.Fetch(1, nats.Context(ctx))
	must(err)
	rejectUpgrade()
	must(messages[0].AckSync(nats.Context(ctx)))
	must(provisionStandardQueue(ctx, js))
	must(provisionStandardQueue(ctx, js))
	stream, err := js.StreamInfo(jobStream)
	must(err)
	if len(stream.Config.Subjects) != 1 || stream.Config.Subjects[0] != Subject || stream.State.Consumers != 1 {
		t.Fatalf("unexpected shared queue: %+v", stream)
	}
	if _, err := js.ConsumerInfo(jobStream, legacyLuaConsumer); !errors.Is(err, nats.ErrConsumerNotFound) {
		t.Fatalf("legacy Lua consumer lookup returned %v", err)
	}
	after, err := js.ConsumerInfo(jobStream, jobConsumer)
	must(err)
	if before.NumPending != 1 || after.NumPending != before.NumPending || after.Delivered != before.Delivered || !after.Created.Equal(before.Created) {
		t.Fatalf("upgrade changed Standard durable or backlog: before=%+v after=%+v", before, after)
	}
}

type queueFixture struct {
	url, ca, dir, name string
	seeds              map[string]string
	pubs               map[string]string
}

func startProtectedQueue(t *testing.T) *queueFixture {
	t.Helper()
	dir := t.TempDir()
	f := &queueFixture{dir: dir, seeds: map[string]string{}, pubs: map[string]string{}}
	commandOK(t, "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1", "-subj", "/CN=localhost", "-addext", "subjectAltName=DNS:localhost", "-keyout", filepath.Join(dir, "server.key"), "-out", filepath.Join(dir, "server.crt"))
	f.ca = filepath.Join(dir, "server.crt")
	conf, err := os.ReadFile("../../deploy/nats-protected.conf")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "nats.conf"), conf, 0600); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"bootstrap", "publisher", "standard", "lua"} {
		f.makeKey(t, role)
	}
	f.writeUsers(t)
	// Mount only public keys and server TLS material, never a client seed.
	mount := func(name string) string { return filepath.Join(dir, name) + ":/etc/podtest-nats/" + name + ":ro,Z" }
	f.name = strings.TrimSpace(commandOK(t, "podman", "run", "-d", "--userns=keep-id", "-p", "127.0.0.1::4222",
		"-v", mount("server.crt"), "-v", mount("server.key"), "-v", mount("nats.conf"), "-v", mount("users.conf"),
		"-v", "/data", "docker.io/library/nats:2.11.8-alpine", "-c", "/etc/podtest-nats/nats.conf"))
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := exec.Command("podman", "logs", f.name).CombinedOutput()
			t.Logf("disposable NATS log: %s", out)
		}
		commandOK(t, "podman", "rm", "-fv", f.name)
	})
	address := strings.TrimSpace(commandOK(t, "podman", "port", f.name, "4222"))
	port, ok := strings.CutPrefix(address, "127.0.0.1:")
	if !ok || port == "" {
		t.Fatalf("unexpected broker port mapping: %q", address)
	}
	f.url = "tls://localhost:" + port
	deadline := time.Now().Add(10 * time.Second)
	for {
		nc, err := connectQueue(f.url, f.ca, f.seeds["bootstrap"], bootstrapInbox, true)
		if err == nil {
			nc.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("protected NATS readiness: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return f
}

func commandOK(t *testing.T, command string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, command, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", command, err, out)
	}
	return string(out)
}

func (f *queueFixture) makeKey(t *testing.T, role string) {
	t.Helper()
	kp, err := nkeys.CreateUser()
	if err != nil {
		t.Fatal(err)
	}
	defer kp.Wipe()
	pub, err := kp.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	seed, err := kp.Seed()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.dir, pub+".seed")
	if err = os.WriteFile(path, seed, 0600); err != nil {
		t.Fatal(err)
	}
	f.pubs[role], f.seeds[role] = pub, path
}

func (f *queueFixture) writeUsers(t *testing.T) {
	t.Helper()
	var config strings.Builder
	for _, role := range []string{"bootstrap", "publisher", "standard", "lua"} {
		fmt.Fprintf(&config, "key_%s = %q\n", role, f.pubs[role])
	}
	if err := os.WriteFile(filepath.Join(f.dir, "users.conf"), []byte(config.String()), 0600); err != nil {
		t.Fatal(err)
	}
}

func (f *queueFixture) connection(t *testing.T, role string) (*nats.Conn, nats.JetStreamContext) {
	t.Helper()
	nc, err := connectQueue(f.url, f.ca, f.seeds[role], "_INBOX.podtest."+role, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	if err != nil {
		t.Fatal(err)
	}
	return nc, js
}

// Use separate connections for publishing and for the fixture's administrative
// assertions. The Invoker subprocess receives only its consumer identity.
func executionQueue(t *testing.T, ctx context.Context, endpoint, role string) (string, nats.JetStreamContext, nats.JetStreamContext, []string) {
	t.Helper()
	if os.Getenv("PODTEST_PROTECTED_ACCEPTANCE") != "1" {
		nc, err := nats.Connect(endpoint)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(nc.Close)
		js, err := nc.JetStream()
		if err != nil {
			t.Fatal(err)
		}
		if err := provisionStandardQueue(ctx, js); err != nil {
			t.Fatal(err)
		}
		return endpoint, js, js, nil
	}
	f := startProtectedQueue(t)
	t.Setenv("PODTEST_NATS_PROFILE", "protected")
	t.Setenv("PODTEST_NATS_CA", f.ca)
	t.Setenv("PODTEST_NATS_BOOTSTRAP_SEED", f.seeds["bootstrap"])
	if err := BootstrapQueue(ctx, f.url); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PODTEST_NATS_BOOTSTRAP_SEED", "")
	t.Setenv("PODTEST_NATS_PUBLISHER_SEED", f.seeds["publisher"])
	_, admin := f.connection(t, "bootstrap")
	_, publish := f.connection(t, "publisher")
	return f.url, publish, admin, []string{
		"PODTEST_NATS_URL=" + f.url,
		"PODTEST_NATS_CONSUMER_SEED=" + f.seeds[role],
		"PODTEST_NATS_PUBLISHER_SEED=", "PODTEST_NATS_BOOTSTRAP_SEED=",
	}
}

func TestProtectedQueueRoles(t *testing.T) {
	if os.Getenv("PODTEST_PROTECTED_ACCEPTANCE") != "1" {
		t.Skip("requires a disposable rootless Podman broker")
	}
	f := startProtectedQueue(t)
	t.Setenv("PODTEST_NATS_PROFILE", "protected")
	t.Setenv("PODTEST_NATS_CA", f.ca)
	t.Setenv("PODTEST_NATS_BOOTSTRAP_SEED", f.seeds["bootstrap"])
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(BootstrapQueue(ctx, f.url))
	_, admin := f.connection(t, "bootstrap")
	publisher, js := f.connection(t, "publisher")
	standard, _ := f.connection(t, "standard")
	lua, luaJS := f.connection(t, "lua")
	cert, err := os.ReadFile(f.ca)
	must(err)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cert) {
		t.Fatal("invalid fixture CA")
	}
	if nc, err := nats.Connect(f.url, nats.Timeout(time.Second), nats.TLSHandshakeFirst(), nats.Secure(&tls.Config{RootCAs: roots})); err == nil {
		nc.Close()
		t.Fatal("broker accepted unauthenticated TLS")
	}
	if nc, err := connectQueue(strings.Replace(f.url, "localhost", "127.0.0.1", 1), f.ca, f.seeds["publisher"], publisherInbox, true); err == nil {
		nc.Close()
		t.Fatal("client accepted wrong hostname")
	}
	wrongCA := filepath.Join(t.TempDir(), "wrong.crt")
	commandOK(t, "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1", "-subj", "/CN=wrong-ca", "-keyout", filepath.Join(filepath.Dir(wrongCA), "wrong.key"), "-out", wrongCA)
	if nc, err := connectQueue(f.url, wrongCA, f.seeds["publisher"], publisherInbox, true); err == nil {
		nc.Close()
		t.Fatal("client accepted an unrelated CA")
	}
	deny := func(nc *nats.Conn, subject string) {
		t.Helper()
		errs := make(chan error, 4)
		nc.SetErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { errs <- err })
		must(nc.Publish(subject, nil))
		must(nc.FlushTimeout(time.Second))
		select {
		case err := <-errs:
			if !strings.Contains(err.Error(), "Permissions Violation") || !strings.Contains(err.Error(), subject) {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatalf("no permission denial for %s", subject)
		}
	}
	deny(publisher, "$JS.API.CONSUMER.MSG.NEXT.PODTEST_JUDGING.podtest-standard")
	deny(publisher, "$JS.API.STREAM.UPDATE.PODTEST_JUDGING")
	deny(standard, "$JS.API.CONSUMER.MSG.NEXT.PODTEST_JUDGING.podtest-scripted-lua")
	deny(lua, "$JS.API.CONSUMER.MSG.NEXT.PODTEST_JUDGING.podtest-scripted-lua")
	_, err = luaJS.ConsumerInfo(jobStream, jobConsumer, nats.Context(ctx))
	must(err)
	deny(lua, Subject)
	_, err = js.Publish(Subject, []byte("backlog"), nats.Context(ctx))
	must(err)
	info, err := admin.ConsumerInfo(jobStream, jobConsumer, nats.Context(ctx))
	must(err)
	old := f.seeds["standard"]
	f.makeKey(t, "standard")
	f.writeUsers(t)
	commandOK(t, "podman", "kill", "--signal=HUP", f.name)
	deadline := time.Now().Add(5 * time.Second)
	for standard.IsConnected() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if standard.IsConnected() {
		t.Fatal("removed Standard identity not disconnected on reload")
	}
	if nc, err := connectQueue(f.url, f.ca, old, "_INBOX.podtest.standard", true); err == nil {
		nc.Close()
		t.Fatal("revoked key accepted")
	}
	f.connection(t, "standard")
	must(lua.FlushTimeout(time.Second))
	must(publisher.FlushTimeout(time.Second))
	must(BootstrapQueue(ctx, f.url))
	after, err := admin.ConsumerInfo(jobStream, jobConsumer, nats.Context(ctx))
	must(err)
	if info.NumPending != 1 || after.NumPending != info.NumPending || after.Delivered != info.Delivered {
		t.Fatalf("rotation changed backlog: before=%+v after=%+v", info, after)
	}
	reconnected := make(chan struct{}, 1)
	publisher.SetReconnectHandler(func(*nats.Conn) {
		select {
		case reconnected <- struct{}{}:
		default:
		}
	})
	commandOK(t, "podman", "restart", f.name)
	select {
	case <-reconnected:
	case <-ctx.Done():
		t.Fatal("publisher did not reconnect over TLS after restart")
	}
	_, postRestart := f.connection(t, "bootstrap")
	pending, err := postRestart.ConsumerInfo(jobStream, jobConsumer, nats.Context(ctx))
	must(err)
	if pending.NumPending != after.NumPending || pending.Delivered != after.Delivered {
		t.Fatalf("restart changed durable backlog: before=%+v after=%+v", after, pending)
	}
}
