package notifier_test

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// globalLogger is everything about the global loggers the library must
// leave alone.
type globalLogger struct {
	flags  int
	prefix string
	writer io.Writer
	slog   *slog.Logger
}

func currentGlobalLogger() globalLogger {
	return globalLogger{log.Flags(), log.Prefix(), log.Writer(), slog.Default()}
}

// captureOutput redirects os.Stdout, os.Stderr, the log package and slog's
// default logger while fn runs, restores them all, and returns everything
// that was written. Only the library and its test receivers run inside fn;
// receivers log through their own discarding loggers.
func captureOutput(t *testing.T, fn func()) string {
	t.Helper()
	before := currentGlobalLogger()
	stdout, stderr := os.Stdout, os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	var piped bytes.Buffer
	var wg sync.WaitGroup
	wg.Go(func() { io.Copy(&piped, r) })
	var logged, slogged bytes.Buffer
	os.Stdout, os.Stderr = w, w
	// slog first: SetDefault with a custom handler also reroutes the log
	// package (and clears its flags), which log.SetOutput then overrides.
	slog.SetDefault(slog.New(slog.NewTextHandler(&slogged, nil)))
	log.SetOutput(&logged)
	swapped := currentGlobalLogger()

	func() {
		defer func() { // restore even if fn fails the test
			if during := currentGlobalLogger(); during != swapped {
				t.Errorf("the global logger was changed while the client ran: %+v, want %+v", during, swapped)
			}
			os.Stdout, os.Stderr = stdout, stderr
			slog.SetDefault(before.slog) // then the log package, which SetDefault changed
			log.SetOutput(before.writer)
			log.SetFlags(before.flags)
			log.SetPrefix(before.prefix)
			w.Close()
			wg.Wait()
			r.Close()
		}()
		fn()
	}()

	if after := currentGlobalLogger(); after != before {
		t.Errorf("global logger changed: before %+v, after %+v", before, after)
	}
	return piped.String() + logged.String() + slogged.String()
}

// quietServer silences a test receiver's own error log, so the capture sees
// only notifier-owned output.
func quietServer(s *http.Server) { s.ErrorLog = log.New(io.Discard, "", 0) }

// LIB-H4 (D13, D29): notifier-owned code writes nothing to stdout, stderr,
// the log package or slog, in every scenario: deliveries, both failure
// categories, timeouts, an interrupted shutdown with not-attempted messages,
// admission refusals, invalid configuration, Close(nil) and repeated Close,
// over HTTP/1 and HTTP/2. Scenarios that make net/http log on its own (such
// as unsolicited bytes on an idle connection) are deliberately avoided (D29).
func TestSilence_Capture(t *testing.T) {
	scenarios := map[string]func(t *testing.T){
		"deliveries and failures over HTTP/1": func(t *testing.T) {
			recv := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
				switch bodyOf(r) {
				case "500":
					w.WriteHeader(http.StatusInternalServerError)
				case "hang":
					<-r.Context().Done()
					panic(http.ErrAbortHandler)
				}
			}}
			e := newEnvHTTP(t, notifier.Config{RequestTimeout: time.Second, MaxConcurrency: 2, QueueCapacity: 4}, recv, quietServer)
			for _, msg := range []string{"ok", "500", "hang", "ok"} {
				mustNotify(t, e.client, []byte(msg))
			}
			time.Sleep(2 * time.Second) // the hanging attempt times out
			e.closeClient(t)
		},
		"interrupted shutdown over HTTP/2": func(t *testing.T) {
			e := newEnvHTTPS(t, notifier.Config{MaxConcurrency: 1, QueueCapacity: 2}, behaving(hanging), quietServer)
			fillInFlight(t, e, 1)
			mustNotify(t, e.client, []byte("queued"))
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			e.client.Close(ctx)
			assertClosedClean(t, e.client, e.net)
		},
		"refusals, invalid configuration and Close edge cases": func(t *testing.T) {
			if _, err := notifier.New(notifier.Config{URL: "ftp://x"}); err == nil {
				t.Error("New accepted an invalid configuration")
			}
			e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: 1, QueueCapacity: 1, MaxMessageSize: 12}, 200)
			fillInFlight(t, e, 1)
			mustNotify(t, e.client, []byte("waiting"))
			for msg, want := range map[string]error{"full": notifier.ErrQueueFull, "much too large": notifier.ErrMessageTooLarge} {
				if err := e.client.Notify([]byte(msg)); err != want {
					t.Errorf("Notify(%q) = %v, want %v", msg, err, want)
				}
			}
			if err := e.client.Close(nil); err == nil {
				t.Error("Close(nil) = nil, want an error")
			}
			h.releaseAll()
			e.closeClient(t)
			if err := e.client.Notify([]byte("closed")); err != notifier.ErrClosed {
				t.Errorf("Notify after Close = %v, want ErrClosed", err)
			}
			e.closeClient(t) // repeated
			var zero notifier.Client
			if err := zero.Notify([]byte("zero")); err != notifier.ErrClosed {
				t.Errorf("zero Client Notify = %v, want ErrClosed", err)
			}
			if err := zero.Close(context.Background()); err == nil {
				t.Error("zero Client Close = nil, want an error")
			}
		},
	}
	for name, run := range scenarios {
		t.Run(name, func(t *testing.T) {
			out := captureOutput(t, func() {
				synctest.Test(t, func(t *testing.T) {
					run(t)
					settleReceiver()
				})
			})
			if out != "" {
				t.Errorf("notifier-owned code wrote output:\n%s", out)
			}
		})
	}
}

// LIB-H4: the library's source contains no way to print or log: no import
// of log or log/slog, no fmt.Print*/fmt.Fprint*, no os.Stdout/os.Stderr and
// no print/println builtins, in every non-test file of the package.
func TestSilence_Static(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		checked[name] = true
		local := map[string]string{} // local name → import path, for fmt and os (aliases included)
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == "log" || path == "log/slog" {
				t.Errorf("%s imports %s", name, path)
			}
			if path == "fmt" || path == "os" {
				as := path
				if imp.Name != nil {
					as = imp.Name.Name
				}
				local[as] = path
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if pkg, ok := x.X.(*ast.Ident); ok {
					sel := x.Sel.Name
					if path := local[pkg.Name]; path == "fmt" && (strings.HasPrefix(sel, "Print") || strings.HasPrefix(sel, "Fprint")) ||
						path == "os" && (sel == "Stdout" || sel == "Stderr") {
						t.Errorf("%s uses %s.%s", name, path, sel)
					}
				}
			case *ast.CallExpr:
				if id, ok := x.Fun.(*ast.Ident); ok && (id.Name == "print" || id.Name == "println") {
					t.Errorf("%s calls the builtin %s", name, id.Name)
				}
			}
			return true
		})
	}
	for _, core := range []string{"client.go", "config.go", "registry.go", "shutdown.go", "transport.go", "worker.go"} {
		if !checked[core] {
			t.Errorf("%s was not checked: the test is not reading the library's files", core)
		}
	}
}

// LIB-H4: using a client outside a bubble (real goroutines and scheduling,
// the in-memory network) leaves the global log and slog loggers exactly as
// they were.
func TestSilence_GlobalLoggerUnchanged(t *testing.T) {
	before := currentGlobalLogger()
	e := newEnv(t, notifier.Config{}, always500())
	for range 3 {
		mustNotify(t, e.client, []byte("m"))
	}
	e.closeClient(t)
	if _, err := notifier.New(notifier.Config{}); err == nil {
		t.Error("New accepted an empty configuration")
	}
	if after := currentGlobalLogger(); after != before {
		t.Errorf("global logger changed: before %+v, after %+v", before, after)
	}
}
