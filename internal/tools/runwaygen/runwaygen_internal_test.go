package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hyperized/uScope/pkg/runways"
)

// The fixtures every test below reads, copies of the library's own.
const (
	airportsFixture = "testdata/airports.csv"
	runwaysFixture  = "testdata/runways.csv"
	brokenFixture   = "testdata/broken.csv"
	missingFixture  = "testdata/does-not-exist.csv"
)

// The flag names, named once.
const (
	flagAirports = "-airports"
	flagRunways  = "-runways"
	flagBase     = "-base"
	flagOut      = "-out"
)

// The placeholder input paths the flag tests feed through parse.
const (
	placeholderA = "a.csv"
	placeholderR = "r.csv"
)

// wantRunways and wantAirports are what Build keeps of the fixtures.
const (
	wantRunways  = 9
	wantAirports = 4
)

// readFixture reads a testdata file.
func readFixture(t *testing.T, path string) []byte {
	t.Helper()

	data, err := os.ReadFile(path) //nolint:gosec // a fixture path named in this file.
	if err != nil {
		t.Fatalf("os.ReadFile(%q) error = %v, want nil", path, err)
	}

	return data
}

// TestRunFromFiles runs the whole generator over the fixtures and checks the
// file it wrote and the line it printed.
func TestRunFromFiles(t *testing.T) {
	t.Parallel()

	out := filepath.Join(t.TempDir(), "runways.bin.gz")

	var stdout bytes.Buffer

	args := []string{flagAirports, airportsFixture, flagRunways, runwaysFixture, flagOut, out}
	if err := run(args, &stdout); err != nil {
		t.Fatalf("run(%v) error = %v, want nil", args, err)
	}

	written := readFixture(t, out)

	set, err := runways.Decode(bytes.NewReader(written))
	if err != nil || set.Len() != wantRunways {
		t.Fatalf("Decode(the output) = %v, %v, want %d runways and no error", set, err, wantRunways)
	}

	want := "wrote " + out + ": 9 runways at 4 airports, " + strconv.Itoa(len(written)) + " bytes\n"
	if stdout.String() != want {
		t.Errorf("run(%v) stdout = %q, want %q", args, stdout.String(), want)
	}
}

// TestRunErrors drives run through every failure a single process can reach on
// its own, without a network.
func TestRunErrors(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name          string
		args          []string
		wantErrIs     error
		wantErrSubstr string
	}{
		{name: "an unknown flag", args: []string{"-nope"}, wantErrSubstr: "parsing flags"},
		{name: "one input path alone", args: []string{flagAirports, airportsFixture}, wantErrIs: errOnePath},
		{
			name:          "a missing airports file",
			args:          []string{flagAirports, missingFixture, flagRunways, runwaysFixture},
			wantErrSubstr: "opening the airports",
		},
		{
			name:          "a missing runways file",
			args:          []string{flagAirports, airportsFixture, flagRunways, missingFixture},
			wantErrSubstr: "opening the runways",
		},
		{
			name:      "an airports file with a short row",
			args:      []string{flagAirports, brokenFixture, flagRunways, runwaysFixture},
			wantErrIs: csv.ErrFieldCount,
		},
		{
			name: "an output path that cannot be created",
			args: []string{
				flagAirports, airportsFixture,
				flagRunways, runwaysFixture,
				flagOut, filepath.Join(t.TempDir(), "missing-parent", "out.bin.gz"),
			},
			wantErrSubstr: "creating",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer

			err := run(testCase.args, &stdout)
			if err == nil {
				t.Fatalf("run(%v) error = nil, want non-nil", testCase.args)
			}

			if testCase.wantErrIs != nil && !errors.Is(err, testCase.wantErrIs) {
				t.Errorf("run(%v) error = %v, want errors.Is %v", testCase.args, err, testCase.wantErrIs)
			}

			if !strings.Contains(err.Error(), testCase.wantErrSubstr) {
				t.Errorf("run(%v) error = %q, want %q in it", testCase.args, err.Error(), testCase.wantErrSubstr)
			}
		})
	}
}

// TestRunRefusesTheWrongHost runs the real fetcher against bases it must turn
// away before it opens a connection, so no network is touched.
func TestRunRefusesTheWrongHost(t *testing.T) {
	t.Parallel()

	for _, base := range []string{
		"https://example.com/ourairports-data",
		"http://davidmegginson.github.io/ourairports-data",
		"https://davidmegginson.github.io.example.com",
		"file:///etc",
	} {
		t.Run(base, func(t *testing.T) {
			t.Parallel()

			err := run([]string{flagBase, base, flagOut, filepath.Join(t.TempDir(), "out.bin.gz")}, &bytes.Buffer{})
			if !errors.Is(err, ErrBase) {
				t.Fatalf("run(base %q) error = %v, want ErrBase", base, err)
			}
		})
	}
}

// TestNewFetcher pins the defaults the real run depends on.
func TestNewFetcher(t *testing.T) {
	t.Parallel()

	got := newFetcher()

	if len(got.hosts) != 1 || got.hosts[0] != defaultHost {
		t.Errorf("newFetcher().hosts = %v, want [%s]", got.hosts, defaultHost)
	}

	if got.client.Timeout != clientTimeout || got.maxBytes != maxDownload {
		t.Errorf("newFetcher() = timeout %v, cap %d, want %v and %d",
			got.client.Timeout, got.maxBytes, clientTimeout, maxDownload)
	}
}

// server serves the two fixtures over TLS, and a few paths that misbehave.
func server(t *testing.T) (*httptest.Server, *fetcher) {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("/ok/airports.csv", func(writer http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != userAgent {
			http.Error(writer, "unexpected user agent", http.StatusTeapot)

			return
		}

		_, _ = writer.Write(readFixture(t, airportsFixture))
	})
	mux.HandleFunc("/ok/runways.csv", func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write(readFixture(t, runwaysFixture))
	})
	mux.HandleFunc("/half/airports.csv", func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write(readFixture(t, airportsFixture))
	})
	mux.HandleFunc("/moved/", func(writer http.ResponseWriter, r *http.Request) {
		target := "/ok/" + strings.TrimPrefix(r.URL.Path, "/moved/")

		http.Redirect(writer, r, target, http.StatusFound) //nolint:gosec // a test server redirecting within itself.
	})
	mux.HandleFunc("/away/", func(writer http.ResponseWriter, r *http.Request) {
		http.Redirect(writer, r, "https://example.invalid/data.csv", http.StatusFound)
	})

	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)

	parsed, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("url.Parse(%q) error = %v, want nil", srv.URL, err)
	}

	return srv, &fetcher{client: srv.Client(), hosts: []string{parsed.Host}, maxBytes: maxDownload}
}

// TestGenerateOverTLS runs the download path against a local server.
func TestGenerateOverTLS(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name      string
		path      string
		wantErrIs error
	}{
		{name: "both files served", path: "/ok"},
		{name: "both files behind a redirect on the same host", path: "/moved"},
		{name: "a redirect to another host", path: "/away", wantErrIs: ErrBase},
		{name: "the airports file missing", path: "/nothing", wantErrIs: ErrStatus},
		{name: "the runways file missing", path: "/half", wantErrIs: ErrStatus},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			srv, from := server(t)
			out := filepath.Join(t.TempDir(), "runways.bin.gz")

			var stdout bytes.Buffer

			err := generate(t.Context(), paths{base: srv.URL + testCase.path, output: out}, from, &stdout)
			if testCase.wantErrIs != nil {
				if !errors.Is(err, testCase.wantErrIs) {
					t.Fatalf("generate() error = %v, want errors.Is %v", err, testCase.wantErrIs)
				}

				return
			}

			if err != nil {
				t.Fatalf("generate() error = %v, want nil", err)
			}

			if !strings.Contains(stdout.String(), "9 runways at 4 airports") {
				t.Errorf("generate() stdout = %q, want 9 runways at 4 airports", stdout.String())
			}
		})
	}
}

// TestFetcherRefuses covers the refusals that need no server answering.
func TestFetcherRefuses(t *testing.T) {
	t.Parallel()

	srv, from := server(t)

	t.Run("a host that is not on the list", func(t *testing.T) {
		t.Parallel()

		other := &fetcher{client: from.client, hosts: []string{defaultHost}, maxBytes: maxDownload}

		if _, err := other.open(t.Context(), srv.URL+"/ok", airportsFile); !errors.Is(err, ErrBase) {
			t.Fatalf("open() error = %v, want ErrBase", err)
		}
	})

	t.Run("plain http", func(t *testing.T) {
		t.Parallel()

		plain := strings.Replace(srv.URL, "https://", "http://", 1)

		if _, err := from.open(t.Context(), plain+"/ok", airportsFile); !errors.Is(err, ErrBase) {
			t.Fatalf("open() error = %v, want ErrBase", err)
		}
	})

	t.Run("a base that is not a url", func(t *testing.T) {
		t.Parallel()

		if _, err := from.open(t.Context(), "https://[::1", airportsFile); !errors.Is(err, ErrBase) {
			t.Fatalf("open() error = %v, want ErrBase", err)
		}
	})

	t.Run("no context", func(t *testing.T) {
		t.Parallel()

		//nolint:staticcheck // a nil context is the one way to make building the request fail.
		if _, err := from.open(nil, srv.URL+"/ok", airportsFile); err == nil { //nolint:revive,staticcheck // as above.
			t.Fatal("open(nil context) error = nil, want one")
		}
	})

	t.Run("a cancelled context", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		if _, err := from.open(ctx, srv.URL+"/ok", airportsFile); !errors.Is(err, context.Canceled) {
			t.Fatalf("open() error = %v, want context.Canceled", err)
		}
	})

	t.Run("a body past the cap", func(t *testing.T) {
		t.Parallel()

		small := &fetcher{client: from.client, hosts: from.hosts, maxBytes: 100}

		body, err := small.open(t.Context(), srv.URL+"/ok", airportsFile)
		if err != nil {
			t.Fatalf("open() error = %v, want nil", err)
		}

		defer func() { _ = body.Close() }()

		if _, err := runways.Build(body, strings.NewReader("")); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("Build() error = %v, want ErrTooLarge", err)
		}
	})
}

// TestBuildRemoteReportsBuildErrors covers a download that arrives fine and is
// not what Build needs.
func TestBuildRemoteReportsBuildErrors(t *testing.T) {
	t.Parallel()

	// Serving the airports file for every path gives Build a runways CSV with
	// the wrong columns.
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write(readFixture(t, airportsFixture))
	})

	wrong := httptest.NewTLSServer(mux)
	t.Cleanup(wrong.Close)

	parsed, err := url.Parse(wrong.URL)
	if err != nil {
		t.Fatalf("url.Parse(%q) error = %v, want nil", wrong.URL, err)
	}

	odd := &fetcher{client: wrong.Client(), hosts: []string{parsed.Host}, maxBytes: maxDownload}

	if _, err := buildRemote(t.Context(), odd, wrong.URL); !errors.Is(err, runways.ErrColumn) {
		t.Fatalf("buildRemote() error = %v, want ErrColumn", err)
	}
}

// TestDownloadFails covers a server that is gone.
func TestDownloadFails(t *testing.T) {
	t.Parallel()

	srv, from := server(t)
	srv.Close()

	if _, err := from.open(t.Context(), srv.URL+"/ok", airportsFile); err == nil ||
		!strings.Contains(err.Error(), "downloading") {
		t.Fatalf("open() error = %v, want a download failure", err)
	}
}

// TestParse covers the flags.
func TestParse(t *testing.T) {
	t.Parallel()

	t.Run("the defaults", func(t *testing.T) {
		t.Parallel()

		got, err := parse(nil, &bytes.Buffer{})
		if err != nil {
			t.Fatalf("parse() error = %v, want nil", err)
		}

		if got != (paths{base: defaultBase, output: defaultOutput}) {
			t.Errorf("parse() = %+v, want the defaults", got)
		}
	})

	t.Run("everything given", func(t *testing.T) {
		t.Parallel()

		args := []string{
			flagAirports, placeholderA, flagRunways, placeholderR,
			flagBase, "https://x", flagOut, "o.gz",
		}

		want := paths{airports: placeholderA, runways: placeholderR, base: "https://x", output: "o.gz"}

		got, err := parse(args, &bytes.Buffer{})
		if err != nil || got != want {
			t.Errorf("parse(%v) = %+v, %v, want every flag read", args, got, err)
		}
	})

	for _, testCase := range []struct {
		name string
		args []string
		want error
	}{
		{name: "an empty output", args: []string{flagOut, ""}, want: errEmptyPath},
		{name: "an empty base", args: []string{flagBase, ""}, want: errEmptyPath},
		{name: "only the airports", args: []string{flagAirports, placeholderA}, want: errOnePath},
		{name: "only the runways", args: []string{flagRunways, placeholderR}, want: errOnePath},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if _, err := parse(testCase.args, &bytes.Buffer{}); !errors.Is(err, testCase.want) {
				t.Errorf("parse(%v) error = %v, want errors.Is %v", testCase.args, err, testCase.want)
			}
		})
	}
}

// errSink is what a failing output looks like to encode.
type errSink struct {
	writeErr error
	closeErr error
}

func (s errSink) Write(data []byte) (int, error) {
	if s.writeErr != nil {
		return 0, s.writeErr
	}

	return len(data), nil
}

func (s errSink) Close() error { return s.closeErr }

// errSinkFailed is the cause an errSink reports.
var errSinkFailed = errors.New("the sink refused it")

// TestEncodeReportsASinkThatFails covers the failures write cannot reach on
// its own, since there is no path that opens and then refuses a write.
func TestEncodeReportsASinkThatFails(t *testing.T) {
	t.Parallel()

	good := []runways.Runway{{
		Airport: "EHAM", LowIdent: "18R", HighIdent: "36L",
		Low: runways.Point{Lat: 52.3, Lon: 4.7}, High: runways.Point{Lat: 52.31, Lon: 4.7},
	}}

	for _, testCase := range []struct {
		name string
		sink errSink
		list []runways.Runway
		want string
	}{
		{name: "the write fails", sink: errSink{writeErr: errSinkFailed}, list: good, want: "writing"},
		{name: "the close fails", sink: errSink{closeErr: errSinkFailed}, list: good, want: "closing"},
		{name: "a runway Encode refuses", sink: errSink{}, list: make([]runways.Runway, 1), want: "encoding"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer

			err := encode(testCase.sink, "out.bin.gz", testCase.list, &stdout)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("encode() error = %v, want one containing %q", err, testCase.want)
			}

			if stdout.Len() != 0 {
				t.Errorf("encode() wrote %q to stdout alongside an error, want nothing", stdout.String())
			}
		})
	}
}

// helperProcessEnv and helperArgsEnv pass a subprocess invocation's intent to
// TestHelperMain, the only test allowed to call main: main ends in os.Exit.
const (
	helperProcessEnv = "RUNWAYGEN_HELPER_PROCESS"
	helperArgsEnv    = "RUNWAYGEN_HELPER_ARGS"
	helperArgSep     = "\x1f"
)

// TestHelperMain is not a test in its own right. Run inside the normal suite
// it returns at once; TestMainSubprocess re-executes this test binary with the
// marker set, and it is that second process whose exit code is checked.
//
//nolint:paralleltest // this is a re-exec target, not a normal test case, and must run alone.
func TestHelperMain(_ *testing.T) {
	if os.Getenv(helperProcessEnv) != "1" {
		return
	}

	os.Args = append([]string{os.Args[0]}, strings.Split(os.Getenv(helperArgsEnv), helperArgSep)...)

	main()
}

// TestMainSubprocess is the only way to reach main, whose two endings are both
// an os.Exit.
func TestMainSubprocess(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name     string
		input    string
		wantExit int
	}{
		{name: "a successful run exits zero", input: airportsFixture, wantExit: exitOK},
		{name: "a failing run exits non-zero", input: missingFixture, wantExit: exitFailure},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			args := []string{
				flagAirports, testCase.input,
				flagRunways, runwaysFixture,
				flagOut, filepath.Join(t.TempDir(), "runways.bin.gz"),
			}

			//nolint:gosec // os.Args[0] is this test binary re-executing itself, not user input.
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHelperMain$")

			cmd.Env = append(os.Environ(),
				helperProcessEnv+"=1",
				helperArgsEnv+"="+strings.Join(args, helperArgSep),
			)

			runErr := cmd.Run()
			exitCode := exitOK

			if exitErr, ok := errors.AsType[*exec.ExitError](runErr); ok {
				exitCode = exitErr.ExitCode()
			} else if runErr != nil {
				t.Fatalf("subprocess(%v) error = %v, want *exec.ExitError or nil", args, runErr)
			}

			if exitCode != testCase.wantExit {
				t.Errorf("subprocess(%v) exit = %d, want %d", args, exitCode, testCase.wantExit)
			}
		})
	}
}
