// -------------------------------------------------------------------------------
// Shared Command State
//
// Author: Alex Freidah
//
// What every command needs regardless of what it does. Embedded rather than
// passed, so that adding a shared concern does not touch every constructor.
// -------------------------------------------------------------------------------

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/hashicorp/cli"
	"github.com/hashicorp/hcl/v2"

	"github.com/afreidah/vagabond/internal/api"
	"github.com/afreidah/vagabond/internal/telemetry"
	"github.com/afreidah/vagabond/internal/tlsconfig"
)

// -------------------------------------------------------------------------
// TYPES
// -------------------------------------------------------------------------

// Meta carries the state shared by every command. Commands print through Ui, so
// a test injects a buffer rather than capturing process streams. Stdin and
// Stdout are held raw for a specification piped in and for output streamed as
// it arrives; ErrStream decides colour and carries the server's log. The rest
// hold the flags several commands share.
type Meta struct {
	Ui        cli.Ui
	Stdin     io.Reader
	Stdout    io.Writer
	ErrStream io.Writer

	address   string
	namespace string
	token     string
	tls       tlsFlags
	jobMeta   metaFlags
	payload   string
}

// color reports whether diagnostics should carry escape sequences.
func (m *Meta) color() bool {
	return useColor(m.ErrStream)
}

// -------------------------------------------------------------------------
// SERVER CLIENT
// -------------------------------------------------------------------------

// Environment variables supplying -address, -namespace and -token when the
// flags are not given.
const (
	addressEnv   = "VAGABOND_ADDR"
	namespaceEnv = "VAGABOND_NAMESPACE"
	tokenEnv     = "VAGABOND_TOKEN"
)

// clientOptions documents the flags every command that talks to a server
// takes, appended to each one's help by clientHelp.
const clientOptions = `Client Options:

  -address <addr>
    The server's address. Defaults to $VAGABOND_ADDR, then
    http://127.0.0.1:4747. The -tls options need an https:// address.

  -token <secret>
    The API token to send, for a server that declares tokens. Defaults to
    $VAGABOND_TOKEN, which keeps the secret out of the process list.

  -tls-ca <path>
    The CA file, or directory of them, the server's certificate must chain
    to. Defaults to $VAGABOND_TLS_CA, then the system's roots.

  -tls-cert <path>, -tls-key <path>
    A client certificate and its key, for a server that requires one. Both or
    neither. Default to $VAGABOND_TLS_CERT and $VAGABOND_TLS_KEY.

  -tls-server-name <name>
    The name the server's certificate must carry. Defaults to
    $VAGABOND_TLS_SERVER_NAME, then the address's host.`

// clientHelp is a client command's usage text followed by the client options.
func clientHelp(text string) string {
	return strings.TrimSpace(text) + "\n\n" + clientOptions
}

// clientFlags registers -address, -token and the -tls flags, which every
// command that talks to a server takes.
func (m *Meta) clientFlags(fs *flag.FlagSet) {
	fs.StringVar(&m.address, "address", os.Getenv(addressEnv), "server address")
	fs.StringVar(&m.token, "token", os.Getenv(tokenEnv), "API token")
	m.tls.register(fs, tlsFromEnv())
}

// namespaceFlag registers -namespace, for the commands that act in one.
func (m *Meta) namespaceFlag(fs *flag.FlagSet) {
	fs.StringVar(&m.namespace, "namespace", os.Getenv(namespaceEnv), "namespace")
}

// metaFlag registers -meta, for the commands that take a job's metadata.
func (m *Meta) metaFlag(fs *flag.FlagSet) {
	fs.Var(&m.jobMeta, "meta", "job metadata as key=value, repeatable")
}

// payloadFlag registers -payload, for the commands that start a run.
func (m *Meta) payloadFlag(fs *flag.FlagSet) {
	fs.StringVar(&m.payload, "payload", "", `file the run's templates read as payload, "-" for standard input`)
}

// connect parses args into fs, which holds the client flags, and returns a
// client for -address with the arguments left, or nil once a problem is
// reported.
func (m *Meta) connect(fs *flag.FlagSet, args []string, want operands, help string) (*api.Client, []string) {
	got, ok := m.parse(fs, args, want, help)
	if !ok {
		return nil, nil
	}

	client, err := m.client()
	if err != nil {
		m.Ui.Error(err.Error())

		return nil, nil
	}

	return client, got
}

// client builds a client from the client flags as parsed: -address, -token
// and the -tls options.
func (m *Meta) client() (*api.Client, error) {
	// net/http checks the server's certificate against the address's host
	tlsConfig, _, err := m.tls.config()
	if err != nil {
		return nil, err
	}

	return api.NewClient(m.address, tlsConfig, m.token)
}

// -------------------------------------------------------------------------
// ARGUMENTS
// -------------------------------------------------------------------------

// operands is how many arguments a command takes, and how it says so.
type operands struct {
	min, max int
	usage    string
}

// noArgs is a command that takes none.
var noArgs = operands{usage: "no arguments."}

// oneArg is a command that takes exactly the one argument name describes.
func oneArg(name string) operands {
	return operands{min: 1, max: 1, usage: "one argument: " + name}
}

// optionalArg is a command that takes the argument name describes, or none.
func optionalArg(name string) operands {
	return operands{max: 1, usage: "at most one argument: " + name}
}

// parse reads the flags and returns the arguments left, reporting a wrong
// number of them with help. False means the problem has been reported.
func (m *Meta) parse(fs *flag.FlagSet, args []string, want operands, help string) ([]string, bool) {
	if err := fs.Parse(args); err != nil {
		return nil, false
	}

	got := fs.Args()
	if len(got) < want.min || len(got) > want.max {
		m.Ui.Error(fmt.Sprintf("This command takes %s\n\n%s", want.usage, help))

		return nil, false
	}

	return got, true
}

// FlagSet returns a ContinueOnError flag set that reports through the UI, so a
// bad flag returns an exit code rather than calling os.Exit.
func (m *Meta) FlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.Usage = func() {}
	fs.SetOutput(uiWriter{ui: m.Ui})

	return fs
}

// interruptible is a context that ends on Ctrl-C or SIGTERM, for a command
// that waits on a run, a stream or a daemon until told to stop.
func interruptible() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// onHangup calls reload on each SIGHUP until ctx ends, for the server and
// agent to read their certificates again, and listens only when one of pairs
// is set. It listens before returning, since a SIGHUP nothing listens for ends
// the process.
func onHangup(ctx context.Context, reload func(), pairs ...*tlsconfig.Pair) {
	if !slices.ContainsFunc(pairs, func(p *tlsconfig.Pair) bool { return p != nil }) {
		return
	}

	hangups := make(chan os.Signal, 1)
	signal.Notify(hangups, syscall.SIGHUP)

	go func() {
		defer signal.Stop(hangups)

		for {
			select {
			case <-ctx.Done():
				return
			case <-hangups:
				reload()
			}
		}
	}()
}

// flushTimeout bounds sending the spans still batched when a command stops.
const flushTimeout = 5 * time.Second

// telemetryHelp describes the metrics and tracing flags the server and agent
// share, after their own logging flags.
const telemetryHelp = `
  -telemetry-bind <addr>
    Serve Prometheus metrics at /metrics on this address, apart from every
    other listener, and on an agent its health at /v1/health. Off by default.

  -pprof
    Serve Go's profiles under /debug/pprof/ on the -telemetry-bind address
    too. Off by default.

  -trace-endpoint <url>
    Send traces to this OTLP gRPC collector, such as
    http://tempo.service.consul:4317: http:// sends plain text and https://
    TLS. Off by default.

  -trace-sample-rate <rate>
    The share of traces kept, from 0 to 1. Defaults to 1.
`

// startTelemetry builds what opts describe for service, logging to ErrStream,
// and serves its metrics until ctx ends. The function returned sends the
// spans still batched, which the command defers.
func (m *Meta) startTelemetry(
	ctx context.Context, opts telemetry.Options, service string,
) (*telemetry.Telemetry, func(), error) {
	tel, err := telemetry.New(ctx, m.ErrStream, opts, service)
	if err != nil {
		return nil, nil, err
	}

	flush := func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), flushTimeout)
		defer cancel()

		_ = tel.Shutdown(ctx)
	}

	if err := tel.Listen(ctx); err != nil {
		flush()

		return nil, nil, err
	}

	return tel, flush, nil
}

// -------------------------------------------------------------------------
// OUTPUT
// -------------------------------------------------------------------------

// apiFailure reports an error from the server and returns the failure exit
// code. A job the server found invalid is reported one diagnostic at a time.
func (m *Meta) apiFailure(err error) int {
	failure, ok := errors.AsType[*api.ResponseError](err)
	if !ok || len(failure.Body.Diagnostics) == 0 {
		return m.Errorf("Error: %s", err)
	}

	diags := make(hcl.Diagnostics, 0, len(failure.Body.Diagnostics))
	for _, d := range failure.Body.Diagnostics {
		diags = append(diags, fromAPI(d))
	}

	renderDiagnostics(m.Ui, nil, diags, m.color())

	return ExitFailure
}

// warnAll shows each warning the server answered with, such as what a job
// plugin warned of.
func (m *Meta) warnAll(warnings []string) {
	for _, w := range warnings {
		m.Ui.Warn("Warning: " + w)
	}
}

// Errorf reports a failure through the UI and returns the failure exit code,
// so that a command can end with a single return statement.
func (m *Meta) Errorf(format string, args ...any) int {
	m.Ui.Error(fmt.Sprintf(format, args...))

	return ExitFailure
}

// columns renders what write prints as aligned, tab-separated columns, with no
// trailing newline.
func columns(write func(w io.Writer)) string {
	var b strings.Builder

	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	write(w)
	_ = w.Flush()

	return strings.TrimRight(b.String(), "\n")
}

// fields renders pairs as "Key = value" lines, aligned to the longest key and
// leaving out a pair whose value is empty, with no trailing newline.
func fields(pairs [][2]string) string {
	width := 0
	for _, p := range pairs {
		width = max(width, len(p[0]))
	}

	var b strings.Builder

	for _, p := range pairs {
		if p[1] != "" {
			_, _ = fmt.Fprintf(&b, "%-*s = %s\n", width, p[0], p[1])
		}
	}

	return strings.TrimRight(b.String(), "\n")
}

// sortedFields turns a map into pairs for fields, ordered by key, so output
// does not change with map iteration order.
func sortedFields(m map[string]string) [][2]string {
	pairs := make([][2]string, 0, len(m))
	for _, key := range slices.Sorted(maps.Keys(m)) {
		pairs = append(pairs, [2]string{key, m[key]})
	}

	return pairs
}

// where names a provider, or one of its agent nodes as provider/node.
func where(provider, node string) string {
	if node == "" {
		return provider
	}

	return provider + "/" + node
}

// uiWriter adapts a cli.Ui to io.Writer so the flag package can report through
// it.
type uiWriter struct {
	ui cli.Ui
}

// Write sends a line to the UI's error stream, trimming the trailing newline
// the flag package adds, since the UI adds its own.
func (w uiWriter) Write(p []byte) (int, error) {
	w.ui.Error(strings.TrimRight(string(p), "\n"))

	return len(p), nil
}
