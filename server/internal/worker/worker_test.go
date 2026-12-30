package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varrovox/varrovox/server/internal/model"
)

func TestLocalWorkerContextCancelAndRestartUnderRace(t *testing.T) {
	pythonBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not in PATH")
	}
	// Create a minimal fake varrovox.cli package in a temp dir that speaks the NDJSON worker protocol
	root := t.TempDir()
	pkgDir := filepath.Join(root, "varrovox")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(pkgDir, "__init__.py"), []byte(""), 0o644)
	_ = os.WriteFile(filepath.Join(pkgDir, "cli.py"), []byte(`import json, sys, time
print(json.dumps({"type": "ready", "pid": 1}), flush=True)
for line in sys.stdin:
    req = json.loads(line)
    rid = req.get("id")
    cmd = req.get("cmd")
    if cmd == "shutdown":
        print(json.dumps({"id": rid, "type": "result", "ok": True, "data": {"bye": True}}), flush=True)
        break
    if cmd == "render" and req.get("book") == "slow":
        print(json.dumps({"id": rid, "type": "progress", "data": {"event": "chapter_start", "chapter": 1}}), flush=True)
        time.sleep(10)
    if cmd == "render" and req.get("book") == "empty_err":
        print(json.dumps({"id": rid, "type": "result", "ok": False, "error": ""}), flush=True)
        continue
    if cmd == "say" and "override" in req:
        ov = req.get("override") or {}
        if ov.get("word") != "Nicklaus" or (ov.get("ipa") or {}).get("b") != "ˈnɪkləs":
            print(json.dumps({"id": rid, "type": "result", "ok": False, "error": f"bad override: {ov}"}), flush=True)
            continue
        print(json.dumps({"id": rid, "type": "result", "ok": True, "data": {"phonemes": ov["ipa"]["b"], "audio_path": req.get("out", ""), "duration_ms": 50}}), flush=True)
        continue
    print(json.dumps({"id": rid, "type": "result", "ok": True, "data": {"slug": req.get("book"), "phonemes": "ok", "audio_path": req.get("out", ""), "duration_ms": 50}}), flush=True)
`), 0o644)

	w := NewLocalWorker(pythonBin, root, root, root, root, 5*time.Second)
	defer w.Close()

	// 1. Normal fast RPC + override serialization
	ov := &model.LexiconEntry{Word: "Nicklaus", IPA: map[string]string{"b": "ˈnɪkləs"}}
	res, err := w.Say(context.Background(), "demo", "Jack Nicklaus", false, "", "b", 1.0, filepath.Join(root, "out.wav"), ov)
	if err != nil || res.Phonemes != "ˈnɪkləs" {
		t.Fatalf("say failed: res=%+v err=%v", res, err)
	}
	if !w.Status().Running {
		t.Fatalf("expected worker running after call")
	}

	// 2. Start a slow render, queue a /say whose ctx cancels while waiting on semaphore:
	// the waiting /say must fail with DeadlineExceeded WITHOUT killing the active render.
	renderCtx, cancelRender := context.WithCancel(context.Background())
	started := make(chan struct{})
	renderDone := make(chan error, 1)
	go func() {
		_, err := w.Render(renderCtx, "slow", []int{1}, func(ev map[string]any) {
			select {
			case <-started:
			default:
				close(started)
			}
		})
		renderDone <- err
	}()
	<-started

	waitCtx, cancelWait := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancelWait()
	if _, err := w.Say(waitCtx, "demo", "hi", false, "", "b", 1.0, filepath.Join(root, "w.wav"), nil); err != context.DeadlineExceeded {
		t.Fatalf("expected DeadlineExceeded on waiting say, got %v", err)
	}
	// Worker must still be running the slow render (not killed by the cancelled waiter!)
	if !w.Status().Running {
		t.Fatalf("cancelled waiter should not have killed the active worker")
	}

	// 3. Now cancel the active render; must unwind cleanly without StdoutPipe/Wait race
	cancelRender()
	if err := <-renderDone; err != context.Canceled {
		t.Fatalf("expected context.Canceled from cancelled render, got %v", err)
	}

	// 4. Subsequent RPC cleanly restarts the worker
	res2, err := w.Say(context.Background(), "demo", "after restart", false, "", "b", 1.0, filepath.Join(root, "ok.wav"), nil)
	if err != nil || res2.Phonemes != "ok" {
		t.Fatalf("expected clean worker restart after cancel, got res=%+v err=%v", res2, err)
	}

	// 5. Empty error string from a failed worker RPC still returns a non-empty Go error
	_, err = w.Render(context.Background(), "empty_err", []int{1}, nil)
	if err == nil || strings.TrimSpace(err.Error()) == "" {
		t.Fatalf("expected non-empty error when worker reports ok=false with empty error, got %v", err)
	}
}

func TestLocalWorkerRecyclesAfterFatalAcceleratorError(t *testing.T) {
	pythonBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not in PATH")
	}
	root := t.TempDir()
	pkgDir := filepath.Join(root, "varrovox")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(pkgDir, "__init__.py"), []byte(""), 0o644)
	_ = os.WriteFile(filepath.Join(pkgDir, "cli.py"), []byte(`import json, os, sys
print(json.dumps({"type": "ready", "pid": os.getpid()}), flush=True)
for line in sys.stdin:
    req = json.loads(line)
    rid = req.get("id")
    cmd = req.get("cmd")
    if cmd == "shutdown":
        print(json.dumps({"id": rid, "type": "result", "ok": True, "data": {"bye": True}}), flush=True)
        break
    if cmd == "render" and req.get("book") == "normal_err":
        print(json.dumps({"id": rid, "type": "result", "ok": False, "error": "ValueError: bad chapter"}), flush=True)
        continue
    if cmd == "render" and req.get("book") == "xpu_oom":
        print(json.dumps({"id": rid, "type": "result", "ok": False, "error": "RuntimeError: level_zero backend failed with error: 38 (UR_RESULT_ERROR_OUT_OF_HOST_MEMORY)"}), flush=True)
        continue
    print(json.dumps({"id": rid, "type": "result", "ok": True, "data": {"pid": os.getpid()}}), flush=True)
`), 0o644)

	w := NewLocalWorker(pythonBin, root, root, root, root, 5*time.Second)
	defer w.Close()

	// Warm start
	if _, err := w.Render(context.Background(), "ok", []int{1}, nil); err != nil {
		t.Fatalf("initial render failed: %v", err)
	}
	pid1 := w.Status().PID
	if pid1 == 0 {
		t.Fatal("expected running worker PID")
	}

	// Non-accelerator error keeps the warm worker alive (same PID)
	if _, err := w.Render(context.Background(), "normal_err", []int{1}, nil); err == nil {
		t.Fatal("expected error for normal_err")
	}
	if !w.Status().Running || w.Status().PID != pid1 {
		t.Fatalf("expected warm worker PID %d to stay alive after non-accelerator error, got %+v", pid1, w.Status())
	}

	// Fatal Level Zero / XPU error recycles the subprocess so poisoned GPU context cannot wedge later jobs
	if _, err := w.Render(context.Background(), "xpu_oom", []int{1}, nil); err == nil || !strings.Contains(err.Error(), "UR_RESULT_ERROR_OUT_OF_HOST_MEMORY") {
		t.Fatalf("expected level_zero error, got %v", err)
	}
	if w.Status().Running {
		t.Fatalf("expected worker to be recycled after fatal accelerator error, got %+v", w.Status())
	}

	// Next call spawns a fresh subprocess with a new PID
	if _, err := w.Render(context.Background(), "ok", []int{1}, nil); err != nil {
		t.Fatalf("render after recycle failed: %v", err)
	}
	pid2 := w.Status().PID
	if pid2 == 0 || pid2 == pid1 {
		t.Fatalf("expected new worker PID after recycle; pid1=%d pid2=%d", pid1, pid2)
	}
}

func TestSanitizedWorkerEnvStripsServerSecrets(t *testing.T) {
	env := sanitizedWorkerEnv(
		[]string{
			"PATH=/usr/bin",
			"VARROVOX_WORKER_TOKEN=supersecret",
			"E2A_WORKER_TOKEN=legacysecret",
			"VARROVOX_LLM_API_KEY=sk-1",
			"ANTHROPIC_API_KEY=sk-ant-1",
			"OPENAI_API_KEY=sk-openai-1",
			"VARROVOX_CF_ACCESS_AUD=aud-123",
			"VARROVOX_DEVICE=cpu",
		},
		"VARROVOX_BOOKS_DIR=/books",
	)
	joined := strings.Join(env, "\n")
	for _, secret := range []string{"supersecret", "legacysecret", "sk-1", "sk-ant-1", "sk-openai-1", "aud-123"} {
		if strings.Contains(joined, secret) {
			t.Fatalf("expected worker env to strip %q, got:\n%s", secret, joined)
		}
	}
	for _, keep := range []string{"PATH=/usr/bin", "VARROVOX_DEVICE=cpu", "VARROVOX_BOOKS_DIR=/books"} {
		if !strings.Contains(joined, keep) {
			t.Fatalf("expected worker env to keep %q, got:\n%s", keep, joined)
		}
	}
}
