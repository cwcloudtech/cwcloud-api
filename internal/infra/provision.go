package infra

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/db"
	"cwcloud-api/internal/drivers"
	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/jinja"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/mail"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/provider"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

// scriptTimeout only prevents a stuck git command from blocking the next instances.
const scriptTimeout = 30 * time.Minute

// The values of Provision.Centralized: what is done with the CI file of the project.
const (
	// CINone: the project has no playbook yet, its CI file is the one of the instance.
	CINone = "none"
	// CIMerge: the CI file of the instance is appended to the one of the project.
	CIMerge = "true"
	// CIKeep: the playbook is already there, only the runner changes.
	CIKeep = "false"
)

//go:embed versions.yml
var versions []byte

// gitnessCLI is the version of the gitness client which the machines install to work on a
// scion repository. The image of the API has the one of versions.yml.
var gitnessCLI = py.Env("GITNESS_CLI_VERSION", version("gitness_cli_version"))

// version reads a version of versions.yml.
func version(name string) string {
	v := map[string]string{}
	if err := yaml.Unmarshal(versions, &v); err != nil || v[name] == "" {
		panic(fmt.Sprintf("versions.yml: no %s: %v", name, err))
	}
	return v[name]
}

// Provision is a machine to create for a registered instance.
type Provision struct {
	Instance *models.Instance
	Email    string
	// Name is the one asked by the user, HashedName the one of the machine.
	Name, HashedName string
	// Image is the one of the operating system.
	Image       string
	Environment *models.Environment
	Project     *models.Project
	// Gitlab is the project as GitLab describes it.
	Gitlab      py.Dict
	GenerateDNS string
	Debug       any
	Centralized string
	// Args are the values of the arguments of the environment, in the order they were
	// sent: the templates may loop on them.
	Args any
}

// Start creates the machine in the background.
func (p *Provision) Start(ctx context.Context) { Go(ctx, "create_instance", p.run) }

func (p *Provision) run(ctx context.Context) error {
	env, err := db.Alchemy(ctx, p.Environment)
	if err != nil {
		return err
	}
	zone, password := py.Val(p.Instance.RootDNSZone), util.RandomBytes(20)
	if err := p.setupAnsible(ctx, util.RandomBytes(20), password); err != nil {
		// no machine is created: the instance doesn't stay "starting", its name can be used again
		return errors.Join(err, set[models.Instance](ctx, p.Instance.ID, py.Dict{"status": "deleted"}))
	}
	name, repo := p.Gitlab["name"], p.Gitlab["http_url_to_repo"]
	if name == nil || repo == nil {
		return errors.New("the GitLab project has no name or no repository")
	}
	if py.IsFalse(p.Debug) {
		mail.CreateInstance(ctx, p.Email, py.Str(repo), p.HashedName, env, password, zone)
	}

	d, err := provider.Driver(py.Val(p.Instance.Provider))
	if err != nil {
		return err
	}
	script, err := p.cloudInit(d.CloudInitScript())
	if err != nil {
		return err
	}
	logger.Debugf(ctx, "[create_instance] creating instance hashed_instance_name = %s", p.HashedName)
	r, err := d.CreateInstance(drivers.WithCloudInit(ctx, script), p.HashedName, env, py.Val(p.Instance.Region), py.Val(p.Instance.Zone),
		py.Val(p.Instance.Type), p.Image, p.GenerateDNS, zone)
	if err != nil {
		return err
	}
	logger.Debugf(ctx, "[create_instance] driver result = %s", py.Str(r))
	if ip, ok := r["ip"]; ok {
		return set[models.Instance](ctx, p.Instance.ID, py.Dict{"ip_address": text(ip)})
	}
	return nil
}

// cloudInit renders the script the machine runs at its first boot.
func (p *Provision) cloudInit(script string) (string, error) {
	src, err := os.ReadFile(config.Path(script + ".j2"))
	if err != nil {
		return "", err
	}
	return jinja.Render(string(src), py.Dict{
		"dynamic_repo":        gitlab.InjectCredentials(py.Str(p.Gitlab["http_url_to_repo"]), py.Str(p.Project.GitUsername), py.Str(p.Project.AccessToken)),
		"git_username":        gitlab.Username,
		"git_email":           gitlab.Email,
		"instance_id":         p.Instance.ID,
		"gitlab_project_name": p.Gitlab["name"],
		"instance_name":       p.Name,
		"debug":               p.Debug,
		"centralized":         p.Centralized,
		"API_URL":             config.APIURL(),
		"scion":               gitlab.IsScion(p.Gitlab),
		"scion_project":       p.Gitlab["path_with_namespace"],
		"gitness_url":         py.Str(p.Project.GitlabHost),
		"gitness_token":       py.Str(p.Project.AccessToken),
		"gitness_cli_version": gitnessCLI,
	}, jinja.Options{TrimBlocks: true, LstripBlocks: true})
}

// scriptArgs are the arguments of ansible_script.sh, which reads the roles after the
// 34 first ones. They're nil when there's no repository to push to.
func (p *Provision) scriptArgs(script, playbooks, rootPassword, accessPassword string) ([]string, error) {
	repo, name, runnersToken := py.AsStr(p.Gitlab["http_url_to_repo"]), py.AsStr(p.Gitlab["name"]), py.AsStr(p.Gitlab["runners_token"])
	_, address, ok := strings.Cut(repo, "//")
	if !ok || name == "" {
		return nil, errors.New("the GitLab project has no name or no repository")
	}
	token := py.Str(p.Project.AccessToken)
	username, _, _ := strings.Cut(p.Email, "@")
	remote := fmt.Sprintf("https://%s:%s@%s", username, token, address)
	if py.IsDisabled(remote) {
		return nil, nil
	}
	if runnersToken == "" {
		return nil, errors.New("the GitLab project has no runners token")
	}
	zone := py.Val(p.Instance.RootDNSZone)
	if py.IsEmpty(zone) {
		zone = ""
	}
	args := []string{
		script,
		"-e", py.Str(p.Environment.Path),
		"-g", name,
		"-n", p.Name,
		"-x", p.HashedName,
		"-c", gitlab.InjectDefaultCredentials(playbooks),
		"-o", gitlab.InjectCredentials(repo, py.Str(p.Project.GitUsername), token),
		"-j", py.Str(p.Project.GitlabHost),
		"-q", p.GenerateDNS,
		"-m", gitlab.Email,
		"-b", p.Email,
		"-u", gitlab.Username,
		"-l", remote,
		"-p", rootPassword,
		"-t", runnersToken,
		"-z", accessPassword,
		"-d", zone,
		"-s", p.Centralized,
	}
	for _, r := range util.SplitList(p.Environment.Roles) {
		args = append(args, py.Str(r))
	}
	return args, nil
}

// scriptEnv are the variables of ansible_script.sh for a scion repository: the gitness
// client uses the token of the project, as git does.
func (p *Provision) scriptEnv() []string {
	if !gitlab.IsScion(p.Gitlab) {
		return nil
	}
	return []string{
		"SCION_PROJECT=" + py.AsStr(p.Gitlab["path_with_namespace"]),
		"SCION_AUTHOR=" + gitlab.Username + " <" + gitlab.Email + ">",
		"GITNESS_URL=" + py.Str(p.Project.GitlabHost),
		"GITNESS_TOKEN=" + py.Str(p.Project.AccessToken),
	}
}

// ansible is held while ansible_script.sh runs: it reads its templates in ansible/ and
// clones the repositories in directories which are the same for every instance.
var ansible sync.Mutex

// setupAnsible pushes the playbook of the instance in the repository of the project.
func (p *Provision) setupAnsible(ctx context.Context, rootPassword, accessPassword string) error {
	playbooks := os.Getenv("GIT_PLAYBOOK_REPO_URL")
	if py.IsDisabled(playbooks) {
		return nil
	}
	root, err := filepath.Abs(config.RootDir)
	if err != nil {
		return err
	}
	args, err := p.scriptArgs(filepath.Join(root, "ansible_script.sh"), playbooks, rootPassword, accessPassword)
	if err != nil || args == nil {
		return err
	}
	files := map[string]string{
		"instance_name.yml.j2": py.Val(p.Environment.EnvironmentTemplate),
		"instance_name.md.j2":  py.Val(p.Environment.DocTemplate),
	}
	if py.IsNotEmpty(p.Args) {
		if files["args_values.json"], err = py.Dumps(py.Obj{{K: "args", V: p.Args}}); err != nil {
			return err
		}
	}

	ansible.Lock()
	defer ansible.Unlock()
	if err := checkWorkDir(root, py.AsStr(p.Gitlab["name"])); err != nil {
		return err
	}
	dir := filepath.Join(root, "ansible")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	defer func() {
		for _, f := range []string{"instance_name.yml.j2", "instance_name.md.j2", "args_values.json"} {
			_ = os.Remove(filepath.Join(dir, f))
		}
	}()
	// the arguments left by an interrupted instance aren't those of this one
	_ = os.Remove(filepath.Join(dir, "args_values.json"))
	for f, content := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(content), 0o600); err != nil {
			return err
		}
	}
	return runScript(ctx, root, args, p.scriptEnv(), py.Str(p.Project.AccessToken), gitlab.Token, rootPassword, accessPassword, py.AsStr(p.Gitlab["runners_token"]))
}

// checkWorkDir protects the application: the script starts with a rm -rf of the
// directory named after the project, inside the one of the application.
func checkWorkDir(root, project string) error {
	if project == "." || !filepath.IsLocal(project) || strings.ContainsAny(project, `/\`) {
		return fmt.Errorf("the name of the project can't be a directory: %q", project)
	}
	dir := filepath.Join(root, project)
	if _, err := os.Stat(dir); err != nil {
		return nil
	}
	for _, clone := range []string{".git", ".gitness-scion"} {
		if _, err := os.Stat(filepath.Join(dir, clone)); err == nil {
			return nil
		}
	}
	return fmt.Errorf("the name of the project is the one of a directory of the API: %q", project)
}

// runScript logs the outcome of the script. The error of a script which failed is the
// last line it wrote. The secrets are masked: the logs may be sent to a chat.
func runScript(ctx context.Context, dir string, args, env []string, secrets ...string) error {
	pairs := []string{}
	for _, s := range secrets {
		if s != "" {
			pairs = append(pairs, s, "***")
		}
	}
	mask := strings.NewReplacer(pairs...)
	logger.Infof(ctx, "[exec_bash_cmd] running cmd = bash %s", mask.Replace(strings.Join(args, " ")))

	ctx, cancel := context.WithTimeout(ctx, scriptTimeout)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "bash", args...) // #nosec G204 -- the script of the application, whose arguments are never read by a shell
	cmd.Env = append(os.Environ(), env...)
	cmd.Dir, cmd.Stdout, cmd.Stderr, cmd.WaitDelay = dir, &stdout, &stderr, 10*time.Second
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		logger.Errorf(ctx, "[exec_bash_cmd] An unexpected error occurred: %v", err)
		return err
	}
	failure := mask.Replace(stderr.String())
	logger.Infof(ctx, "[exec_bash_cmd] status = %d, stdout = %s, stderr = %s", cmd.ProcessState.ExitCode(), mask.Replace(stdout.String()), failure)
	if err != nil {
		failure = strings.TrimSpace(failure)
		return fmt.Errorf("the playbook of the instance can't be made (%w): %s", err, failure[strings.LastIndexByte(failure, '\n')+1:])
	}
	return nil
}
