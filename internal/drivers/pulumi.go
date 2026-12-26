package drivers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/pulumi/pulumi/sdk/v3/go/auto"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optdestroy"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optpreview"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optup"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

// Pulumi deprecated the legacy DIY (filestate) layout: the stacks created with it fail
// with "Legacy DIY state is deprecated, please upgrade your state to project mode".
// `pulumi state upgrade` runs at startup and, until it has succeeded once, again before
// a stack operation, at most every PULUMI_STATE_UPGRADE_RETRY seconds. A failure is only
// logged as a warning.

var pulumiEnv = map[string]string{
	"PULUMI_DIY_BACKEND_IGNORE_DEPRECATION_ERROR": "1",
	"PULUMI_DIY_BACKEND_NO_LEGACY_WARNING":        "1",
}

// The stack operations run the pulumi CLI with the environment of the process.
func init() {
	for k, v := range pulumiEnv {
		if _, ok := os.LookupEnv(k); !ok {
			_ = os.Setenv(k, v)
		}
	}
}

var (
	upgradeRetry = time.Duration(py.EnvInt("PULUMI_STATE_UPGRADE_RETRY", 600)) * time.Second
	upgrade      struct {
		sync.Mutex
		done bool
		last time.Time
	}
)

// UpgradeState upgrades the state to the project mode, and tells whether it has been
// done. Without force, a recent failure isn't tried again.
func UpgradeState(ctx context.Context, force bool) bool {
	upgrade.Lock()
	defer upgrade.Unlock()
	if upgrade.done || (!force && !upgrade.last.IsZero() && time.Since(upgrade.last) < upgradeRetry) {
		return upgrade.done
	}
	upgrade.last = time.Now()
	out, err := runUpgrade(context.WithoutCancel(ctx))
	if err != nil {
		logger.Warnf(ctx, "[pulumi_state] pulumi state upgrade failed (ignored): %v", err)
		return false
	}
	upgrade.done = true
	if out = strings.TrimSpace(out); out == "" {
		out = "nothing to do"
	}
	logger.Infof(ctx, "[pulumi_state] state upgraded: %s", out)
	return true
}

func runUpgrade(ctx context.Context) (string, error) {
	cmd, err := auto.NewPulumiCommand(nil)
	if err != nil {
		return "", err
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	env := make([]string, 0, len(pulumiEnv))
	for k, v := range pulumiEnv {
		env = append(env, k+"="+v)
	}
	stdout, stderr, _, err := cmd.Run(ctx, dir, nil, nil, nil, env, "state", "upgrade", "--yes", "--non-interactive")
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr))
	}
	return stdout, nil
}

// StartStateUpgrade upgrades the state in the background: the startup isn't delayed.
func StartStateUpgrade(ctx context.Context) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.Warnf(ctx, "[pulumi_state] pulumi state upgrade failed (ignored): %v", r)
			}
		}()
		UpgradeState(ctx, true)
	}()
}

var notInProjectName = regexp.MustCompile(`[^a-zA-Z0-9_\-.]`)

// ProjectName is the pulumi project of a name. The project mode refuses what isn't in
// [a-zA-Z0-9_.-] (the email used for the buckets and the registries): it's replaced
// unless PULUMI_SANITIZE_PROJECT_NAME is false.
func ProjectName(name string) string {
	if !py.IsTrue(py.Env("PULUMI_SANITIZE_PROJECT_NAME", "true")) {
		return name
	}
	return notInProjectName.ReplaceAllString(name, "_")
}

type (
	// openStack is create, select or create_or_select.
	openStack func(ctx context.Context, stack, project string, program pulumi.RunFunc, opts ...auto.LocalWorkspaceOption) (auto.Stack, error)

	// setting is a configuration value of a stack. An unset one is an error, as it
	// would otherwise be replaced by an empty value in the state.
	setting struct {
		key   string
		value string
		ok    bool
	}

	// stackRun is an operation on a stack.
	stackRun struct {
		stack, project string
		preview        bool   // shows the changes on the standard output first
		op             string // name in the logs, create_or_select_stack by default
		open           openStack
		program        pulumi.RunFunc
		config         []setting
	}
)

func errNoSetting(key string) error { return fmt.Errorf("%s isn't configured", key) }

func value(key, v string) setting { return setting{key, v, true} }

func fromEnv(key, name string) setting {
	v, ok := os.LookupEnv(name)
	return setting{key, v, ok}
}

// cloudflareSetting is the token given to the stacks which may create a record there.
func cloudflareSetting() []setting {
	if t := os.Getenv("CLOUDFLARE_API_TOKEN"); py.IsNotEmpty(t) {
		return []setting{value("cloudflare:api_token", t)}
	}
	return nil
}

// with opens the stack, sets its configuration, and calls f. The operation isn't
// cancelled with the request: an interrupted update leaves a locked state and orphaned
// resources behind it.
func (r stackRun) with(ctx context.Context, f func(ctx context.Context, s auto.Stack) error) error {
	ctx = context.WithoutCancel(ctx)
	UpgradeState(ctx, false)
	if r.open == nil {
		r.op, r.open = "create_or_select_stack", auto.UpsertStackInlineSource
	}
	if r.program == nil {
		r.program = func(*pulumi.Context) error { return nil }
	}
	s, err := r.open(ctx, r.stack, r.project, r.program)
	if w := s.Workspace(); w != nil {
		defer os.RemoveAll(w.WorkDir()) // it holds the credentials of the configuration
	}
	if err != nil {
		if !auto.IsCreateStack409Error(err) {
			logger.Warnf(ctx, "[pulumi_state] %s failed: stack = %s, project = %s, e.type = %T, e.msg = %v", r.op, r.stack, r.project, err, err)
		}
		return err
	}
	for _, c := range r.config {
		if !c.ok {
			return errNoSetting(c.key)
		}
		if err := s.SetConfig(ctx, c.key, auto.ConfigValue{Value: c.value}); err != nil {
			return err
		}
	}
	return f(ctx, s)
}

// up creates or updates the stack, and returns its outputs.
func (r stackRun) up(ctx context.Context, opts ...optup.Option) (py.Dict, error) {
	return apply(ctx, r, opts...)
}

// apply is replaced by the tests.
var apply = func(ctx context.Context, r stackRun, opts ...optup.Option) (py.Dict, error) {
	out := py.Dict{}
	err := r.with(ctx, func(ctx context.Context, s auto.Stack) error {
		if r.preview {
			if _, err := s.Preview(ctx, optpreview.ProgressStreams(os.Stdout)); err != nil {
				return err
			}
		}
		res, err := s.Up(ctx, opts...)
		for k, v := range res.Outputs {
			out[k] = v.Value
		}
		return err
	})
	return out, err
}

// destroy deletes the resources of an existing stack. The stack stays, empty, unless
// remove is set.
func (r stackRun) destroy(ctx context.Context, remove bool) error {
	r.op, r.open = "select_stack", auto.SelectStackInlineSource
	return r.with(ctx, func(ctx context.Context, s auto.Stack) error {
		var opts []optdestroy.Option
		if remove {
			opts = append(opts, optdestroy.ProgressStreams(os.Stdout))
		}
		if _, err := s.Destroy(ctx, opts...); err != nil {
			return err
		}
		if remove {
			return s.Workspace().RemoveStack(ctx, s.Name())
		}
		return nil
	})
}

// DestroyStack deletes the resources of a stack (removal of an instance). The name of
// the project is sanitized here.
func DestroyStack(ctx context.Context, stackName, projectName string) error {
	return stackRun{stack: stackName, project: ProjectName(projectName)}.destroy(ctx, false)
}

var errNoOutput = errors.New("missing output of the pulumi stack")

// output is a mandatory output of a stack.
func output(out py.Dict, key string) (any, error) {
	v, ok := out[key]
	if !ok {
		return nil, fmt.Errorf("%w: %s", errNoOutput, key)
	}
	return v, nil
}
