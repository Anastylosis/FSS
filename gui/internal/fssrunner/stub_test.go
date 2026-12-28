package fssrunner

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary doubles as a fake fss when stubEnv is set.
const stubEnv = "FSSRUNNER_STUB"

func TestMain(m *testing.M) {
	if os.Getenv(stubEnv) == "1" {
		os.Exit(stubMain(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func stubRunner(t *testing.T) *Runner {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := New(exe)
	// The race runtime otherwise sleeps 1s before a clean exit.
	r.Env = []string{stubEnv + "=1", "GORACE=atexit_sleep_ms=0"}
	return r
}

// copyStub copies the test binary to a fresh path. Not a hard link: Windows
// refuses to delete any name of a running executable.
func copyStub(t *testing.T, exe string) string {
	t.Helper()
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "fss-old"+filepath.Ext(exe))
	if err := os.WriteFile(dst, b, 0o755); err != nil {
		t.Fatal(err)
	}
	return dst
}

const (
	stubTargetLine  = `{"formatVersion":1,"command":"scrape","type":"target","ok":true,"result":{"url":"https://example.com/a","siteId":"ex","mode":"incremental","status":"saved","scenesSaved":1,"stoppedEarly":false,"failures":{"transport":0,"parse":0,"absent":0,"unknown":0},"written":[],"elapsedSeconds":0},"error":null}`
	stubSummaryOK   = `{"formatVersion":1,"command":"scrape","type":"summary","ok":true,"result":{"targets":1,"saved":1,"failed":0,"refused":0,"skipped":0,"interrupted":false},"error":null}`
	stubSummaryStop = `{"formatVersion":1,"command":"scrape","type":"summary","ok":false,"result":{"targets":1,"saved":0,"failed":0,"refused":0,"skipped":0,"interrupted":true},"error":{"code":"interrupted","message":"interrupted"}}`
)

func stubMain(args []string) int {
	if len(args) == 0 {
		return 99
	}
	target := ""
	for i, a := range args {
		if a == "--" && i+1 < len(args) {
			target = args[i+1]
		}
		if f, ok := strings.CutPrefix(a, "--targets-from="); ok {
			b, err := os.ReadFile(f)
			if err != nil {
				return 96
			}
			if fi, err := os.Stat(f); err == nil {
				fmt.Fprintf(os.Stderr, "TARGETSFILE=%s MODE=%o\n", f, fi.Mode().Perm())
			}
			lines := strings.Split(strings.TrimSpace(string(b)), "\n")
			fmt.Fprintf(os.Stderr, "COUNT=%d\n", len(lines))
			target = lines[0]
		}
	}
	if len(args) == 2 && args[1] == "--help" {
		return stubHelp(args[0])
	}
	if len(args) == 1 && args[0] == "--help" {
		return stubHelp("")
	}
	switch args[0] {
	case "version":
		return stubGolden("version-offline.json.golden")
	case "config":
		return stubGolden("config_path.json.golden")
	case "doctor":
		fmt.Println(`{"formatVersion":1,"command":"doctor","ok":false,"result":{"allOk":false,"checks":[{"section":"Config","name":"config file","ok":false,"detail":"broken"}]},"error":{"code":"error","message":"1 check failed"}}`)
		fmt.Fprintln(os.Stderr, "Error: 1 check failed")
		return 1
	case "check":
		return stubCheck(target, args)
	case "scrape":
		return stubScrape(target, args)
	case "forget":
		return stubForget(target, args)
	}
	return 99
}

// stubHelp mimics fss's help; FSSRUNNER_STUB_OLD=1 plays an fss without the
// newer commands and flags.
func stubHelp(cmd string) int {
	old := os.Getenv("FSSRUNNER_STUB_OLD") == "1"
	switch cmd {
	case "":
		fmt.Println("Available Commands:\n  check         Check whether a URL is supported\n  config        Manage FSS configuration")
		if !old {
			fmt.Println("  forget        Remove studios from the store, keeping a copy you can restore")
		}
	case "config":
		fmt.Println("Manage FSS configuration\n\nAvailable Commands:\n  init        Create a default config file\n  path        Print the config file path")
		if !old {
			fmt.Println("  get         Print settings\n  set         Change one setting")
		}
	case "scrape":
		fmt.Println("Flags:\n      --stale string   only scrape studios not scraped within this window")
		if !old {
			fmt.Println("      --targets-from string   also scrape the studio URLs listed in this file")
			fmt.Println("      --progress[=true|false]   with --format json, also stream start, total, progress and warning lines")
		}
	}
	return 0
}

func stubGolden(name string) int {
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", name))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 98
	}
	_, _ = os.Stdout.Write(b)
	return 0
}

// stubGoldenExit prints a golden's envelope and exits with the code its
// trailing "exit: N" line records.
func stubGoldenExit(name string) int {
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", name))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 98
	}
	body, code := splitExit(b)
	_, _ = os.Stdout.Write(bytes.ReplaceAll(body, []byte(`"<TS>"`), []byte(`"2026-01-02T03:04:05Z"`)))
	return code
}

func stubForget(target string, args []string) int {
	has := func(flag string) bool {
		for _, a := range args {
			if a == flag {
				return true
			}
		}
		return false
	}
	switch {
	case target == "stub://args":
		fmt.Printf(`{"formatVersion":1,"command":"forget","ok":true,"result":{"mode":"forget","applied":false,"store":{"kind":"sqlite","path":"x"},"studios":[{"url":%q,"status":"would_remove","scenes":0,"softDeleted":0,"priceSnapshots":0,"runs":0}],"totals":{"studios":1,"scenes":0,"priceSnapshots":0,"runs":0,"exports":0,"notFound":0},"swept":[]},"error":null}`+"\n", strings.Join(args, " "))
		return 0
	case has("--restore") && target == "skipped":
		return stubGoldenExit("forget_restore_skipped.json.golden")
	case has("--restore"):
		return stubGoldenExit("forget_restore.json.golden")
	case has("--all"):
		return stubGoldenExit("forget_all_refused.json.golden")
	case has("--apply"):
		return stubGoldenExit("forget_apply.json.golden")
	case target == "https://absent.example.com":
		return stubGoldenExit("forget_not_found.json.golden")
	}
	return stubGoldenExit("forget_dry_run.json.golden")
}

func stubCheck(target string, args []string) int {
	switch target {
	case "stub://fail":
		fmt.Println(`{"formatVersion":1,"command":"check","ok":false,"result":null,"error":{"code":"config","message":"boom","httpStatus":403}}`)
		fmt.Fprintln(os.Stderr, "Error: boom")
		return 1
	case "stub://bigstderr":
		chunk := strings.Repeat("x", 1023) + "\n"
		for range 200 {
			_, _ = os.Stderr.WriteString(chunk)
		}
		fmt.Fprintln(os.Stderr, "Error: tail-marker")
		return stubGolden("check_supported.json.golden")
	case "stub://garbage":
		fmt.Println("this is not json")
		return 1
	case "stub://slow":
		time.Sleep(time.Hour)
		return 0
	case "stub://args":
		q := make([]string, len(args))
		for i, a := range args {
			q[i] = fmt.Sprintf("%q", a)
		}
		fmt.Printf(`{"formatVersion":1,"command":"check","ok":true,"result":{"url":"x","supported":true,"patterns":[%s]},"error":null}`+"\n", strings.Join(q, ","))
		return 0
	}
	return 97
}

func stubScrape(target string, args []string) int {
	switch target {
	case "stub://stream":
		fmt.Println(stubTargetLine)
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Println(stubSummaryStop)
		return 3
	case "stub://ignore":
		signal.Ignore(os.Interrupt, syscall.SIGTERM)
		fmt.Println(stubTargetLine)
		time.Sleep(time.Hour)
		return 0
	case "stub://big":
		big := strings.Repeat("a", 2<<20)
		fmt.Println(strings.Replace(stubTargetLine, "https://example.com/a", big, 1))
		fmt.Println(stubSummaryOK)
		return 0
	case "stub://lines":
		for _, l := range []string{
			`{"formatVersion":1,"command":"scrape","type":"start","ok":true,"result":{"url":"https://example.com/a","siteId":"ex","creator":"Jo","mode":"full","index":2,"count":3},"error":null}`,
			`{"formatVersion":1,"command":"scrape","type":"total","ok":true,"result":{"url":"https://example.com/a","total":40},"error":null}`,
			`{"formatVersion":1,"command":"scrape","type":"progress","ok":true,"result":{"url":"https://example.com/a","scenes":20,"total":40},"error":null}`,
			`{"formatVersion":1,"command":"scrape","type":"progress","ok":true,"result":{"url":"https://example.com/a","scenes":30,"total":40,"final":true},"error":null}`,
			`{"formatVersion":1,"command":"scrape","type":"warning","ok":true,"result":{"level":"warn","code":"fetch_error","message":"slow down"},"error":null}`,
			`{"formatVersion":1,"command":"scrape","type":"heartbeat","ok":true,"result":{"n":1},"error":null}`,
			`not json at all`,
			``,
			stubTargetLine,
			stubSummaryOK,
		} {
			fmt.Println(l)
		}
		return 0
	case "stub://refused":
		fmt.Println(strings.Replace(strings.Replace(stubTargetLine, `"ok":true`, `"ok":false`, 1), `"status":"saved"`, `"status":"refused","refusalReason":"zero_scenes"`, 1))
		fmt.Println(`{"formatVersion":1,"command":"scrape","type":"summary","ok":false,"result":{"targets":1,"saved":0,"failed":0,"refused":1,"skipped":0,"interrupted":false},"error":{"code":"refused","message":"refused destructive save","reason":"zero_scenes"}}`)
		return 2
	case "stub://nosummary":
		fmt.Fprintln(os.Stderr, "Error: crashed")
		return 1
	case "stub://args":
		fmt.Printf(`{"formatVersion":1,"command":"scrape","type":"warning","ok":true,"result":{"message":%q},"error":null}`+"\n", strings.Join(args, " "))
		fmt.Println(stubSummaryOK)
		return 0
	}
	return 97
}

// waitGoroutines fails if goroutines started during the test outlive it.
func waitGoroutines(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<16)
			t.Fatalf("goroutines: %d > %d\n%s", runtime.NumGoroutine(), before, buf[:runtime.Stack(buf, true)])
		}
		time.Sleep(5 * time.Millisecond)
	}
}
