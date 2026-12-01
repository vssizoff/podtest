package judging

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"podtest/internal/artifact"
	"podtest/internal/db"
	pb "podtest/internal/invokerpb"
	"podtest/internal/problem"
)

func TestStandardSubmissionExecution(t *testing.T) {
	binary, url, socket, image := os.Getenv("PODTEST_STANDARD_WORKER"), os.Getenv("PODTEST_NATS_URL"), os.Getenv("PODTEST_PODMAN_SOCKET"), os.Getenv("PODTEST_STANDARD_SH_IMAGE_ID")
	if os.Getenv("PODTEST_ARTIFACT_ACCEPTANCE") != "1" || binary == "" {
		t.Skip("requires disposable PostgreSQL, HTTPS MinIO, JetStream and the Standard worker")
	}
	if (url == "" && os.Getenv("PODTEST_PROTECTED_ACCEPTANCE") != "1") || socket == "" || image == "" {
		t.Fatal("set PODTEST_NATS_URL, PODTEST_PODMAN_SOCKET and PODTEST_STANDARD_SH_IMAGE_ID")
	}
	load := 0
	if value := os.Getenv("PODTEST_STANDARD_LOAD"); value != "" {
		var err error
		load, err = strconv.Atoi(value)
		if err != nil || load < 1 || load > 1000 {
			t.Fatal("PODTEST_STANDARD_LOAD must be between 1 and 1000")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second+time.Duration(load)*5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.Migrate(ctx, pool))
	store, err := artifact.New(pool)
	must(err)
	must(store.Init(ctx))
	var user, contest, task string
	must(pool.QueryRow(ctx, `WITH u AS (INSERT INTO users(display_name) VALUES('Standard execution') RETURNING id),
		c AS (INSERT INTO contests(title,created_by,status) SELECT 'Standard execution',id,'open' FROM u RETURNING id),
		p AS (INSERT INTO problems(title,created_by) SELECT 'Echo',id FROM u RETURNING id),
		part AS (INSERT INTO contest_participants(contest_id,user_id) SELECT c.id,u.id FROM c,u),
		settings AS (INSERT INTO contest_settings(contest_id) SELECT id FROM c)
		SELECT u.id,c.id,p.id FROM u,c,p`).Scan(&user, &contest, &task))
	manager := problem.Manager{Pool: pool, Artifacts: store}
	revision, err := manager.Create(ctx, task, problem.RevisionInput{Format: "standard"})
	must(err)
	_, err = pool.Exec(ctx, `INSERT INTO problem_statements(revision_id,locale,source,rendered_html,renderer_version,digest) VALUES($1,'en','Echo','Echo','1',$2)`, revision.ID, fmt.Sprintf("%064x", 1))
	must(err)
	must(manager.SetLanguage(ctx, task, revision.ID, "posix_sh"))
	var archive bytes.Buffer
	zipper := zip.NewWriter(&archive)
	for name, data := range map[string]string{
		"standard.json": `{"version":1,"language":"posix_sh","build":"package_source","checker":"exact_bytes","limits":{"wall_ms":20000,"output_bytes":4096},"groups":[{"id":"main","scoring":"sum"}],"tests":[{"id":"echo","group":"main","input":"tests/input","answer":"tests/answer","points_milli":1000}]}`,
		"tests/input":   "hello\n", "tests/answer": "hello\n",
	} {
		file, err := zipper.Create(name)
		must(err)
		_, err = file.Write([]byte(data))
		must(err)
	}
	must(zipper.Close())
	must(manager.SetPackage(ctx, user, task, revision.ID, archive.Bytes()))
	must(manager.EditPackageFile(ctx, user, task, revision.ID, "tests/input", []byte("edited\n"), false))
	must(manager.EditPackageFile(ctx, user, task, revision.ID, "tests/answer", []byte("edited\n"), false))
	must(manager.Validate(ctx, task, revision.ID))
	must(manager.Publish(ctx, user, task, revision.ID))
	cp, err := manager.Attach(ctx, user, contest, problem.AttachInput{ProblemID: task, RevisionID: revision.ID, MaxScore: "1", VerdictVisibility: "tests"})
	must(err)
	sub, err := (Submissions{Pool: pool, Artifacts: store}).Submit(ctx, user, contest, cp, "posix_sh", []byte("exec cat\n"))
	must(err)
	var attempt, run string
	must(pool.QueryRow(ctx, `SELECT id,run_id FROM judging_attempts WHERE submission_id=$1`, sub.ID).Scan(&attempt, &run))
	url, js, inspect, queueEnv := executionQueue(t, ctx, url, "standard")
	must(dispatch(ctx, pool, js))
	invoker := uuid.NewString()
	server := &standardCrashControl{ArtifactControl: &ArtifactControl{Pool: pool, Store: store}, committed: make(chan *pb.Event, 1), started: make(chan *pb.Event, 1), cancelled: make(chan *pb.Event, 1)}
	control, _, tlsEnv := artifactClients(t, invoker, server)
	state := t.TempDir()
	must(os.Chmod(state, 0700))
	config := filepath.Join(t.TempDir(), "config.json")
	data, err := json.Marshal(map[string]any{"invoker_id": invoker, "state_dir": state, "podman_socket": socket, "libpod_api_version": os.Getenv("PODTEST_LIBPOD_API_VERSION")})
	must(err)
	must(os.WriteFile(config, data, 0600))
	command := func(mode string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, binary, mode, config)
		cmd.Env = append(os.Environ(), tlsEnv...)
		cmd.Env = append(cmd.Env, queueEnv...)
		if os.Getenv("PODTEST_STANDARD_JS_IMAGE_ID") == "" {
			cmd.Env = append(cmd.Env, "PODTEST_STANDARD_JS_IMAGE_ID="+image)
		}
		return cmd
	}
	if len(queueEnv) != 0 {
		wrongCA := filepath.Join(t.TempDir(), "wrong.crt")
		commandOK(t, "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1", "-subj", "/CN=wrong-ca", "-keyout", filepath.Join(filepath.Dir(wrongCA), "wrong.key"), "-out", wrongCA)
		for _, fault := range []struct{ env, want string }{
			{"PODTEST_NATS_CA=" + wrongCA, "TlsCertificateNotVerified"},
			{"PODTEST_NATS_CONSUMER_SEED=", "InvalidNatsCredentialPath"},
		} {
			probe := command("work-standard-once")
			probe.Env = append(probe.Env, fault.env)
			if out, err := probe.CombinedOutput(); err == nil || !bytes.Contains(out, []byte(fault.want)) {
				t.Fatalf("protected worker should fail closed (%s): %v\n%s", fault.want, err, out)
			}
		}
	}
	if load > 0 {
		started := time.Now()
		subs := Submissions{Pool: pool, Artifacts: store}
		for i := 1; i < load; i++ {
			_, err := subs.Submit(ctx, user, contest, cp, "posix_sh", []byte("exec cat\n"))
			must(err)
		}
		publishStarted := time.Now()
		publisherCtx, stopPublisher := context.WithCancel(ctx)
		publisherDone := make(chan error, 1)
		go func() { publisherDone <- RunWorker(publisherCtx, pool, url) }()
		defer stopPublisher()
		poll := time.NewTicker(50 * time.Millisecond)
		defer poll.Stop()
		for {
			var count int
			var oldest float64
			must(pool.QueryRow(ctx, `SELECT count(*),coalesce(max(extract(epoch FROM e.published_at-e.created_at)),0)::float8
				FROM outbox_events e JOIN queue_entries q ON q.attempt_id::text=e.dedup_key
				WHERE q.contest_id=$1 AND e.published_at IS NOT NULL`, contest).Scan(&count, &oldest))
			if count == load {
				elapsed := time.Since(publishStarted)
				t.Logf("publisher baseline: %d jobs in %s (%.2f/s), max age at publication %.2fs", count,
					elapsed.Round(time.Millisecond), float64(count-1)/elapsed.Seconds(), oldest)
				break
			}
			select {
			case err := <-publisherDone:
				t.Fatalf("publisher exited before dispatch: %v", err)
			case <-ctx.Done():
				t.Fatalf("only %d/%d outbox records published: %v", count, load, ctx.Err())
			case <-poll.C:
			}
		}
		stopPublisher()
		must(<-publisherDone)
		before, err := inspect.ConsumerInfo(jobStream, jobConsumer)
		must(err)
		if before.NumPending != uint64(load) {
			t.Fatalf("queued before restore: %d, want %d", before.NumPending, load)
		}
		if hook := os.Getenv("PODTEST_NATS_RESTORE_HOOK"); hook != "" {
			if out, err := exec.CommandContext(ctx, hook).CombinedOutput(); err != nil {
				t.Fatalf("JetStream restore: %v\n%s", err, out)
			}
			restored, err := nats.Connect(url, nats.RetryOnFailedConnect(true))
			must(err)
			defer restored.Close()
			js, err = restored.JetStream()
			must(err)
			after, err := js.ConsumerInfo(jobStream, jobConsumer, nats.Context(ctx))
			must(err)
			if after.NumPending != before.NumPending || after.Delivered != before.Delivered {
				t.Fatalf("consumer state changed after restore: %+v", after)
			}
		}
		// Exercise the ordinary service without the simulated ACK crashes below.
		server.progressDropped.Store(true)
		server.dropped.Store(true)
		service := command("serve-standard")
		service.Stdout, service.Stderr = os.Stdout, os.Stderr
		must(service.Start())
		defer service.Process.Kill()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			var finished, total int
			must(pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE j.status='finished' AND j.verdict='accepted' AND q.status='done'), count(*)
				FROM judging_attempts j JOIN queue_entries q ON q.attempt_id=j.id WHERE q.contest_id=$1`, contest).Scan(&finished, &total))
			info, err := inspect.ConsumerInfo(jobStream, jobConsumer, nats.Context(ctx))
			must(err)
			if finished == load && total == load && info.NumPending == 0 && info.NumAckPending == 0 {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("load timed out with %d/%d accepted, %d pending and %d unacked", finished, load, info.NumPending, info.NumAckPending)
			case <-ticker.C:
			}
		}
		must(service.Process.Signal(syscall.SIGTERM))
		must(service.Wait())
		t.Logf("%d jobs accepted and acknowledged in %s", load, time.Since(started).Round(time.Millisecond))
		return
	}
	first := command("work-standard-once")
	var workerLog bytes.Buffer
	first.Stdout, first.Stderr = &workerLog, &workerLog
	must(first.Start())
	done := make(chan error, 1)
	go func() { done <- first.Wait() }()
	select {
	case <-server.started:
		items, err := (Submissions{Pool: pool}).Attempts(ctx, sub.ID, "manager")
		must(err)
		if len(items) != 1 || items[0].Phase != "testing" || !slices.Equal(items[0].ActiveTests, []string{"echo"}) {
			t.Errorf("expected live test progress, got %+v", items)
		}
		must(first.Process.Kill())
		if err := <-done; err == nil {
			t.Fatal("worker exited before the simulated progress crash")
		}
	case err := <-done:
		t.Fatalf("worker exited before test start: %v\n%s", err, &workerLog)
	case <-ctx.Done():
		<-done
		t.Fatalf("test start not observed: %v\n%s", ctx.Err(), &workerLog)
	}
	workerLog.Reset()
	first = command("work-standard-once")
	first.Stdout, first.Stderr = &workerLog, &workerLog
	must(first.Start())
	go func() { done <- first.Wait() }()
	var terminal *pb.Event
	select {
	case terminal = <-server.committed:
		must(first.Process.Kill())
		if err := <-done; err == nil {
			t.Fatal("worker exited before the simulated crash")
		}
	case err := <-done:
		t.Fatalf("worker exited before terminal commit: %v\n%s", err, &workerLog)
	case <-ctx.Done():
		<-done
		t.Fatalf("terminal commit not observed: %v\n%s", ctx.Err(), &workerLog)
	}
	if out, err := command("work-standard-once").CombinedOutput(); err != nil {
		t.Fatalf("worker could not replay the terminal event: %v\n%s", err, out)
	}
	if server.replays.Load() != 1 {
		t.Fatalf("terminal duplicate ACKs = %d", server.replays.Load())
	}
	if server.progressReplays.Load() != 1 {
		t.Fatalf("test start duplicate ACKs = %d", server.progressReplays.Load())
	}
	var result, verdict, score, testVerdict, groupScore, queue string
	must(pool.QueryRow(ctx, `SELECT j.status,j.verdict,j.base_score::text,t.verdict,g.score::text,q.status
		FROM judging_attempts j JOIN test_results t ON t.attempt_id=j.id AND t.test_id='echo'
		JOIN subgroup_results g ON g.attempt_id=j.id AND g.subgroup_id='main' JOIN queue_entries q ON q.attempt_id=j.id
		WHERE j.id=$1`, attempt).Scan(&result, &verdict, &score, &testVerdict, &groupScore, &queue))
	if result != "finished" || verdict != "accepted" || score != "1.000000" || testVerdict != "accepted" || groupScore != score || queue != "done" {
		t.Fatalf("persisted results: %q %q %q %q %q %q", result, verdict, score, testVerdict, groupScore, queue)
	}
	var kinds []string
	must(pool.QueryRow(ctx, `SELECT array_agg(kind ORDER BY sequence) FILTER (WHERE sequence>0) FROM judging_events WHERE attempt_id=$1`, attempt).Scan(&kinds))
	wantKinds := []string{"run_started", "build_started", "build_finished", "test_started", "artifact_created", "test_finished", "subgroup_score", "problem_score", "attempt_finished"}
	if !slices.Equal(kinds, wantKinds) {
		t.Fatalf("ordered run events = %v, want %v", kinds, wantKinds)
	}
	stale := proto.CloneOf(terminal)
	id := uuid.New()
	stale.EventId = id[:]
	stale.Sequence++
	stale.FencingToken = make([]byte, 32)
	if _, err := control.Report(ctx, stale); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("Report with stale fence: %v", err)
	}
	info, err := inspect.ConsumerInfo(jobStream, jobConsumer)
	must(err)
	if info.NumAckPending != 0 || info.NumPending != 0 {
		t.Fatalf("queue still has unconfirmed deliveries: %+v", info)
	}
	if _, err := os.Stat(filepath.Join(state, "standard-runs", run, "done")); err != nil {
		t.Fatalf("local durable completion: %v", err)
	}

	// Lose a second run before its terminal event. Expiration should produce
	// one replacement with an independent fence, including on repeated sweeps.
	lost, err := (Submissions{Pool: pool, Artifacts: store}).Submit(ctx, user, contest, cp, "posix_sh", []byte("exec cat\n"))
	must(err)
	var lostAttempt, lostRun string
	must(pool.QueryRow(ctx, `SELECT id,run_id FROM judging_attempts WHERE submission_id=$1`, lost.ID).Scan(&lostAttempt, &lostRun))
	claim := &pb.ClaimRequest{AttemptId: lostAttempt, RunId: lostRun, InvokerId: invoker, ProcessEpoch: uuid.NewString()}
	_, err = control.Heartbeat(ctx, &pb.HeartbeatRequest{InvokerId: invoker, ProtocolVersion: 1, Capacity: 1, ExecutionFormats: []string{"standard"}})
	must(err)
	grant, err := control.Claim(ctx, claim)
	must(err)
	_, err = pool.Exec(ctx, `UPDATE judging_attempts SET lease_until=now()-interval '1 second' WHERE id=$1`, lostAttempt)
	must(err)
	must(recoverExpired(ctx, pool))
	must(retryExpiredStandard(ctx, pool))
	must(retryExpiredStandard(ctx, pool))
	var replacement, replacementRun, reason, parent string
	must(pool.QueryRow(ctx, `SELECT id,run_id,trigger_reason,retry_of FROM judging_attempts WHERE submission_id=$1 AND attempt_number=2`, lost.ID).Scan(&replacement, &replacementRun, &reason, &parent))
	if replacement == lostAttempt || replacementRun == lostRun || reason != "lease_recovery" || parent != lostAttempt {
		t.Fatalf("invalid replacement %s/%s %s %s", replacement, replacementRun, reason, parent)
	}
	_, err = control.RenewLease(ctx, &pb.RunLease{AttemptId: lostAttempt, RunId: lostRun, InvokerId: invoker, ProcessEpoch: claim.ProcessEpoch, FencingToken: grant.FencingToken})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("old attempt renewed after replacement: %v", err)
	}
	must(dispatch(ctx, pool, js))
	service := command("serve-standard")
	var serviceLog bytes.Buffer
	service.Stdout, service.Stderr = &serviceLog, &serviceLog
	must(service.Start())
	serviceDone := make(chan error, 1)
	go func() { serviceDone <- service.Wait() }()
	defer service.Process.Kill()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	donePath := filepath.Join(state, "standard-runs", replacementRun, "done")
	for {
		if _, err := os.Stat(donePath); err == nil {
			break
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		select {
		case err := <-serviceDone:
			t.Fatalf("service exited before replacement completed: %v\n%s", err, &serviceLog)
		case <-ctx.Done():
			<-serviceDone
			t.Fatalf("service did not complete replacement: %v\n%s", ctx.Err(), &serviceLog)
		case <-ticker.C:
		}
	}
	must(service.Process.Signal(syscall.SIGTERM))
	if err := <-serviceDone; err != nil {
		t.Fatalf("service shutdown: %v\n%s", err, &serviceLog)
	}
	must(pool.QueryRow(ctx, `SELECT status,verdict,base_score::text FROM judging_attempts WHERE id=$1`, replacement).Scan(&result, &verdict, &score))
	if result != "finished" || verdict != "accepted" || score != "1.000000" {
		t.Fatalf("replacement results: %q %q %q", result, verdict, score)
	}
	// Cancel after the solution container is running. Interrupt the worker
	// after the cancellation commits to exercise durable acknowledgement replay.
	subs := Submissions{Pool: pool, Artifacts: store}
	slow, err := subs.Submit(ctx, user, contest, cp, "posix_sh", []byte("exec sleep 30\n"))
	must(err)
	var slowAttempt, slowRun string
	must(pool.QueryRow(ctx, `SELECT id,run_id FROM judging_attempts WHERE submission_id=$1`, slow.ID).Scan(&slowAttempt, &slowRun))
	must(dispatch(ctx, pool, js))
	worker := command("work-standard-once")
	workerLog.Reset()
	worker.Stdout, worker.Stderr = &workerLog, &workerLog
	must(worker.Start())
	defer worker.Process.Kill()
	go func() { done <- worker.Wait() }()
	listContainers := func() []byte {
		out, err := exec.CommandContext(ctx, "podman", "--remote", "--url", "unix://"+socket,
			"ps", "--all", "--filter", "label=podtest.run_id="+slowRun, "--format", "{{.State}}").Output()
		must(err)
		return out
	}
	for !bytes.Contains(listContainers(), []byte("running")) {
		select {
		case err := <-done:
			t.Fatalf("worker exited before running container: %v\n%s", err, &workerLog)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	pending, err := subs.Cancel(ctx, user, slow.ID, slowAttempt)
	must(err)
	if !pending {
		t.Fatal("active cancellation did not enter pending state")
	}
	select {
	case event := <-server.cancelled:
		if event.AttemptId != slowAttempt || len(bytes.TrimSpace(listContainers())) != 0 {
			t.Error("cancellation committed before the run's containers were removed")
		}
		must(worker.Process.Kill())
		<-done
	case err := <-done:
		t.Fatalf("worker exited before cancelling: %v\n%s", err, &workerLog)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if out, err := command("work-standard-once").CombinedOutput(); err != nil {
		t.Fatalf("worker could not replay cancellation: %v\n%s", err, out)
	}
	if server.cancelReplays.Load() != 1 {
		t.Fatalf("cancellation duplicate ACKs = %d", server.cancelReplays.Load())
	}
	var clean bool
	must(pool.QueryRow(ctx, `SELECT j.status='cancelled' AND j.verdict IS NULL AND j.base_score IS NULL AND q.status='done'
		FROM judging_attempts j JOIN queue_entries q ON q.attempt_id=j.id WHERE j.id=$1`, slowAttempt).Scan(&clean))
	if !clean {
		t.Fatal("cancelled attempt retained results or a queue reservation")
	}
	if entries, err := os.ReadDir(filepath.Join(state, "container-journal-v1")); err == nil && len(entries) != 0 {
		t.Fatalf("worker left %d resource ownership records", len(entries))
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	// Interrupt after ACK and a committed progress event, then simulate elapsed
	// execution time by expiring the saved deadline while the worker is stopped.
	timed, err := subs.Submit(ctx, user, contest, cp, "posix_sh", []byte("exec sleep 30\n"))
	must(err)
	var timedAttempt, timedRun string
	must(pool.QueryRow(ctx, `SELECT id,run_id FROM judging_attempts WHERE submission_id=$1`, timed.ID).Scan(&timedAttempt, &timedRun))
	must(dispatch(ctx, pool, js))
	server.progressDropped.Store(false)
	worker = command("work-standard-once")
	must(worker.Start())
	defer worker.Process.Kill()
	go func(cmd *exec.Cmd) { done <- cmd.Wait() }(worker)
	select {
	case event := <-server.started:
		if event.RunId != timedRun {
			t.Fatalf("unexpected progress run: %s", event.RunId)
		}
		info, err := inspect.ConsumerInfo(jobStream, jobConsumer)
		must(err)
		if info.NumAckPending != 0 {
			t.Fatal("progress started before JetStream ACK")
		}
		must(worker.Process.Kill())
		<-done
	case err := <-done:
		t.Fatalf("worker exited before deadline fault: %v", err)
	case <-ctx.Done():
		t.Fatal("progress before deadline fault not observed")
	}
	deadline := filepath.Join(state, "standard-runs", timedRun, "deadline")
	saved, err := os.ReadFile(deadline)
	must(err)
	boot, _, ok := bytes.Cut(saved, []byte("\n"))
	if !ok || len(boot) != 36 {
		t.Fatalf("invalid persisted deadline: %q", saved)
	}
	must(os.WriteFile(deadline, append(boot, '\n', '1'), 0600))
	// Return Unavailable after committing the timeout to simulate a lost ACK
	// without requiring another process restart.
	server.timeoutAckLost.Store(true)
	service = command("serve-standard")
	serviceLog.Reset()
	service.Stdout, service.Stderr = &serviceLog, &serviceLog
	must(service.Start())
	defer service.Process.Kill()
	go func(cmd *exec.Cmd) { serviceDone <- cmd.Wait() }(service)
	waitDone := func(run string) {
		t.Helper()
		for {
			if _, err := os.Stat(filepath.Join(state, "standard-runs", run, "done")); err == nil {
				return
			} else if !os.IsNotExist(err) {
				t.Fatal(err)
			}
			select {
			case err := <-serviceDone:
				t.Fatalf("service exited before %s completed: %v\n%s", run, err, &serviceLog)
			case <-ctx.Done():
				t.Fatalf("run %s did not complete: %v", run, ctx.Err())
			case <-ticker.C:
			}
		}
	}
	waitDone(timedRun)
	var outcome string
	must(pool.QueryRow(ctx, `SELECT j.status,q.status,e.payload->>'outcome' FROM judging_attempts j
		JOIN queue_entries q ON q.attempt_id=j.id JOIN judging_events e ON e.attempt_id=j.id AND e.sequence=j.last_sequence
		WHERE j.id=$1`, timedAttempt).Scan(&result, &queue, &outcome))
	if result != "timeout" || queue != "done" || outcome != "timeout" || server.timeoutReplays.Load() != 1 {
		t.Fatalf("timeout recovery: status=%q queue=%q outcome=%q duplicate ACKs=%d", result, queue, outcome, server.timeoutReplays.Load())
	}
	// Hold renewals down past the safety margin of a shortened lease. The
	// worker must retire its local claim and leave recovery to the Backend.
	server.shortenLease.Store(true)
	server.rejectRenew.Store(true)
	unavailable, err := subs.Submit(ctx, user, contest, cp, "posix_sh", []byte("exec sleep 30\n"))
	must(err)
	var unavailableRun string
	must(pool.QueryRow(ctx, `SELECT run_id FROM judging_attempts WHERE submission_id=$1`, unavailable.ID).Scan(&unavailableRun))
	must(dispatch(ctx, pool, js))
	for {
		if _, err := os.Stat(filepath.Join(state, "standard-runs", unavailableRun, "lease-ended")); err == nil {
			break
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		select {
		case err := <-serviceDone:
			t.Fatalf("service exited during sustained renewal failure: %v\n%s", err, &serviceLog)
		case <-ctx.Done():
			t.Fatal("worker did not retire the local lease")
		case <-ticker.C:
		}
	}
	server.rejectRenew.Store(false)
	if server.rejectedRenews.Load() < 2 {
		t.Fatal("worker did not retry during sustained renewal failure")
	}
	must(pool.QueryRow(ctx, `SELECT status FROM judging_attempts WHERE run_id=$1`, unavailableRun).Scan(&result))
	if result != "assigned" && result != "running" {
		t.Fatalf("retired lease reported a terminal state: %s", result)
	}
	server.failRenew.Store(true)
	next, err := subs.Submit(ctx, user, contest, cp, "posix_sh", []byte("exec cat\n"))
	must(err)
	var nextRun string
	must(pool.QueryRow(ctx, `SELECT run_id FROM judging_attempts WHERE submission_id=$1`, next.ID).Scan(&nextRun))
	must(dispatch(ctx, pool, js))
	waitDone(nextRun)
	must(service.Process.Signal(syscall.SIGTERM))
	must(<-serviceDone)
	must(pool.QueryRow(ctx, `SELECT status,verdict FROM judging_attempts WHERE run_id=$1`, nextRun).Scan(&result, &verdict))
	if result != "finished" || verdict != "accepted" || server.failRenew.Load() {
		t.Fatalf("next job after timeout with a transient renewal failure: %s/%s (renew fault pending: %v)", result, verdict, server.failRenew.Load())
	}
	if len(queueEnv) != 0 {
		// Release acceptance must execute JavaScript, not merely inspect its image.
		jsRevision, err := manager.Create(ctx, task, problem.RevisionInput{Format: "standard"})
		must(err)
		_, err = pool.Exec(ctx, `INSERT INTO problem_statements(revision_id,locale,source,rendered_html,renderer_version,digest) VALUES($1,'en','Echo','Echo','1',$2)`, jsRevision.ID, fmt.Sprintf("%064x", 1))
		must(err)
		must(manager.SetLanguage(ctx, task, jsRevision.ID, "javascript"))
		var packageJS bytes.Buffer
		zipJS := zip.NewWriter(&packageJS)
		for name, data := range map[string]string{
			"standard.json": `{"version":1,"language":"javascript","build":"package_source","checker":"exact_bytes","limits":{"wall_ms":20000,"output_bytes":4096},"groups":[{"id":"main","scoring":"sum"}],"tests":[{"id":"echo","group":"main","input":"tests/input","answer":"tests/answer","points_milli":1000}]}`,
			"tests/input":   "hello\n", "tests/answer": "hello\n",
		} {
			file, err := zipJS.Create(name)
			must(err)
			_, err = file.Write([]byte(data))
			must(err)
		}
		must(zipJS.Close())
		must(manager.SetPackage(ctx, user, task, jsRevision.ID, packageJS.Bytes()))
		must(manager.Validate(ctx, task, jsRevision.ID))
		must(manager.Publish(ctx, user, task, jsRevision.ID))
		jsTask, err := manager.Attach(ctx, user, contest, problem.AttachInput{ProblemID: task, RevisionID: jsRevision.ID, MaxScore: "1", VerdictVisibility: "tests", Position: 1})
		must(err)
		subJS, err := subs.Submit(ctx, user, contest, jsTask, "javascript", []byte("process.stdin.pipe(process.stdout);\n"))
		must(err)
		must(dispatch(ctx, pool, js))
		if out, err := command("work-standard-once").CombinedOutput(); err != nil {
			t.Fatalf("JavaScript worker: %v\n%s", err, out)
		}
		must(pool.QueryRow(ctx, `SELECT status, coalesce(verdict,'') FROM judging_attempts WHERE submission_id=$1`, subJS.ID).Scan(&result, &verdict))
		if result != "finished" || verdict != "accepted" {
			t.Fatalf("JavaScript result: %s/%s", result, verdict)
		}
	}

	// Stall an actual HTTPS download past the run deadline. Keep Report
	// unavailable for several retries, then allow the same WAL entry through.
	downloadStarted := make(chan struct{}, 1)
	download := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case downloadStarted <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer download.Close()
	certPath := filepath.Join(t.TempDir(), "download-ca.pem")
	must(os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: download.Certificate().Raw}), 0600))
	blocked, err := subs.Submit(ctx, user, contest, cp, "posix_sh", []byte("exec cat\n"))
	must(err)
	var blockedRun string
	must(pool.QueryRow(ctx, `SELECT run_id FROM judging_attempts WHERE submission_id=$1`, blocked.ID).Scan(&blockedRun))
	server.stalledDownload.Store(download.URL + "/stalled")
	server.rejectTimeoutReports.Store(4)
	must(dispatch(ctx, pool, js))
	data, err = json.Marshal(map[string]any{"invoker_id": invoker, "state_dir": state, "podman_socket": socket,
		"libpod_api_version": os.Getenv("PODTEST_LIBPOD_API_VERSION"), "run_timeout_seconds": 3})
	must(err)
	must(os.WriteFile(config, data, 0600))
	worker = command("work-standard-once")
	worker.Env = append(worker.Env, "PODTEST_ARTIFACT_ORIGIN="+download.URL, "PODTEST_ARTIFACT_CA="+certPath)
	if out, err := worker.CombinedOutput(); err != nil {
		t.Fatalf("timeout during input download: %v\n%s", err, out)
	}
	select {
	case <-downloadStarted:
	default:
		t.Fatal("worker did not reach the stalled HTTPS download")
	}
	var events []string
	must(pool.QueryRow(ctx, `SELECT j.status, array_agg(e.kind ORDER BY e.sequence) FILTER (WHERE e.sequence>0)
		FROM judging_attempts j JOIN judging_events e ON e.attempt_id=j.id WHERE j.run_id=$1 GROUP BY j.id`, blockedRun).Scan(&result, &events))
	if result != "timeout" || !slices.Equal(events, []string{"attempt_finished"}) || server.rejectTimeoutReports.Load() != 0 {
		t.Fatalf("download timeout: status=%s events=%v remaining report faults=%d", result, events, server.rejectTimeoutReports.Load())
	}
}

type standardCrashControl struct {
	*ArtifactControl
	committed            chan *pb.Event
	started              chan *pb.Event
	cancelled            chan *pb.Event
	replays              atomic.Int32
	dropped              atomic.Bool
	progressReplays      atomic.Int32
	progressDropped      atomic.Bool
	cancelReplays        atomic.Int32
	timeoutAckLost       atomic.Bool
	timeoutReplays       atomic.Int32
	failRenew            atomic.Bool
	shortenLease         atomic.Bool
	rejectRenew          atomic.Bool
	rejectedRenews       atomic.Int32
	stalledDownload      atomic.Value // string, set only after the normal scenarios
	rejectTimeoutReports atomic.Int32
}

func (s *standardCrashControl) Claim(ctx context.Context, req *pb.ClaimRequest) (*pb.ClaimResponse, error) {
	grant, err := s.ArtifactControl.Claim(ctx, req)
	if err == nil && s.shortenLease.Swap(false) {
		err = s.Pool.QueryRow(ctx, `UPDATE judging_attempts SET lease_until=clock_timestamp()+interval '21 seconds'
			WHERE id=$1 RETURNING floor(extract(epoch FROM lease_until))::bigint`, req.AttemptId).Scan(&grant.LeaseExpiresUnix)
	}
	if url, _ := s.stalledDownload.Load().(string); err == nil && url != "" {
		grant.BundleUrl = url
	}
	return grant, err
}

func (s *standardCrashControl) RenewLease(ctx context.Context, lease *pb.RunLease) (*pb.RenewLeaseResponse, error) {
	if s.rejectRenew.Load() {
		s.rejectedRenews.Add(1)
		return nil, status.Error(codes.Unavailable, "simulated sustained renewal failure")
	}
	if s.failRenew.Swap(false) {
		return nil, status.Error(codes.Unavailable, "simulated transient renewal failure")
	}
	return s.ArtifactControl.RenewLease(ctx, lease)
}

func (s *standardCrashControl) Report(ctx context.Context, event *pb.Event) (*pb.Acknowledgement, error) {
	if event.Kind == pb.Event_RUN_FINISHED && event.Outcome == "timeout" && s.rejectTimeoutReports.Load() > 0 {
		s.rejectTimeoutReports.Add(-1)
		return nil, status.Error(codes.Unavailable, "simulated report outage before commit")
	}
	ack, err := s.ArtifactControl.Report(ctx, event)
	if err == nil && event.Kind == pb.Event_RUN_CANCELLED {
		if ack.Duplicate {
			s.cancelReplays.Add(1)
			return ack, nil
		}
		s.cancelled <- proto.CloneOf(event)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err == nil && event.Kind == pb.Event_TEST_STARTED {
		if ack.Duplicate {
			s.progressReplays.Add(1)
		} else if !s.progressDropped.Swap(true) {
			s.started <- proto.CloneOf(event)
			<-ctx.Done()
			return nil, ctx.Err()
		}
	}
	if err != nil || event.Kind != pb.Event_RUN_FINISHED {
		return ack, err
	}
	if event.Outcome == "timeout" {
		if ack.Duplicate {
			s.timeoutReplays.Add(1)
		} else if s.timeoutAckLost.Swap(false) {
			return nil, status.Error(codes.Unavailable, "simulated lost timeout ACK")
		}
		return ack, nil
	}
	if ack.Duplicate {
		s.replays.Add(1)
		return ack, nil
	}
	if s.dropped.Swap(true) {
		return ack, nil
	}
	s.committed <- proto.CloneOf(event)
	<-ctx.Done()
	return nil, ctx.Err()
}
