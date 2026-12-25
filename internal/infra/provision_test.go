package infra

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

func provision() *Provision {
	return &Provision{
		Instance: &models.Instance{ID: 7, RootDNSZone: py.Ptr("comwork.dev")},
		Email:    "ada@parity.dev", Name: "web-1", HashedName: "web-1-abc123", GenerateDNS: "true",
		Environment: &models.Environment{Path: py.Ptr("wp"), Roles: py.Ptr("docker;gitlab-runner")},
		Project:     &models.Project{GitUsername: py.Ptr("root"), AccessToken: py.Ptr(`a&b"<`), GitlabHost: py.Ptr("https://git.parity.dev")},
		Gitlab:      py.Dict{"name": "p", "http_url_to_repo": "https://git.parity.dev/g/p.git", "runners_token": "GR1"},
	}
}

// testdata/cloud-init.json is the output of jinja2 for the two scripts.
func TestCloudInit(t *testing.T) {
	defer func(root, user, email string) { config.RootDir, gitlab.Username, gitlab.Email = root, user, email }(config.RootDir, gitlab.Username, gitlab.Email)
	config.RootDir, gitlab.Username, gitlab.Email = "../..", "", ""
	t.Setenv("API_URL", "http://localhost:5000")
	b, err := os.ReadFile("testdata/cloud-init.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Script, Centralized, Want string
		Debug                     any
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		p := provision()
		p.Centralized, p.Debug = c.Centralized, c.Debug
		if got, err := p.cloudInit(c.Script); err != nil || got != c.Want {
			t.Errorf("%s centralized=%s debug=%v: %v\n%s", c.Script, c.Centralized, c.Debug, err, got)
		}
	}
}

// A machine whose project is a scion one works with the gitness client, and the same token.
func TestScion(t *testing.T) {
	defer func(root string) { config.RootDir = root }(config.RootDir)
	config.RootDir = "../.."
	for _, script := range []string{"cloud-init.yml", "cloud-init.sh"} {
		for _, centralized := range []string{CINone, CIMerge, CIKeep} {
			p := provision()
			if p.Centralized = centralized; p.scriptEnv() != nil {
				t.Error("a git project has the variables of scion")
			}
			p.Project.AccessToken = py.Ptr("glpat-1")
			p.Gitlab["repository_type"], p.Gitlab["path_with_namespace"] = gitlab.Scion, "g/p"
			if env := strings.Join(p.scriptEnv(), "|"); !strings.Contains(env, "SCION_PROJECT=g/p|") || !strings.HasSuffix(env, "|GITNESS_TOKEN=glpat-1") {
				t.Errorf("env = %s", env)
			}
			got, err := p.cloudInit(script)
			if err != nil {
				t.Fatal(err)
			}
			for want, n := range map[string]int{
				"git clone": 0, "git push": 0, "git pull": 0, `gitness scion clone "g/p" "p"`: 1, `GITNESS_TOKEN="glpat-1"`: 1, "gitness scion land": 1,
				"gitness scion amend": map[string]int{CINone: 1, CIMerge: 1}[centralized],
			} {
				if strings.Count(got, want) != n {
					t.Errorf("%s centralized=%s: %q isn't there %d times:\n%s", script, centralized, want, n, got)
				}
			}
		}
	}
}

// A machine which failed sends its log: whatever it holds, the body has to be valid JSON.
func TestCloudInitError(t *testing.T) {
	defer func(root string) { config.RootDir = root }(config.RootDir)
	config.RootDir = "../.."
	p := provision()
	p.Centralized = CINone
	script, err := p.cloudInit("cloud-init.yml")
	if err != nil {
		t.Fatal(err)
	}
	from, to := strings.Index(script, "  # the errors on"), strings.Index(script, " -X POST ")
	if from < 0 || to < from {
		t.Fatalf("the error handler isn't found:\n%s", script)
	}
	file := filepath.Join(t.TempDir(), "log")
	send := strings.ReplaceAll(script[from:to], "/var/log/cloud-init-output.log", file)
	for log, want := range map[string]string{
		"ok\nfatal: FAILED! => {\"msg\": \"no\\n 'x' $HOME `id` * \\\"}\nerror: 2\n": `fatal: FAILED! => {"msg": "no\n 'x' $HOME ` + "`id`" + ` * \"} error: 2 `,
		"\x1b[31mError\x1b[0m\ta\x00b\r\n":                                           " [31mError [0m a b ",
		"error \xff\xc3 \xc3\xa9t\xc3\xa9\n":                                         "error t ",
		"all good\n":                                                                 "",
		"":                                                                           "",
		strings.Repeat("error \"\\\n", 9000):                                         strings.Repeat("error \"\\ ", 9000)[9*9000-16000:],
	} {
		if err := os.WriteFile(file, []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-c", "curl() { printf %s \"$5\"; }\n"+send)
		out, err := cmd.Output()
		var body map[string]string
		if err != nil || json.Unmarshal(out, &body) != nil || body["error"] != want {
			t.Errorf("%.80q: %v, sent %.300s", log, err, out)
		}
	}
}

// The script reads its roles from the 35th argument.
func TestScriptArgs(t *testing.T) {
	p := provision()
	p.Centralized = CINone
	args, err := p.scriptArgs("/app/ansible_script.sh", "https://git.parity.dev/playbook.git", "root-pw", "access-pw")
	if err != nil {
		t.Fatal(err)
	}
	if roles := strings.Join(args[35:], ","); roles != "docker,gitlab-runner" {
		t.Errorf("roles = %s", roles)
	}
	delete(p.Gitlab, "runners_token")
	if _, err := p.scriptArgs("s", "https://git.parity.dev/playbook.git", "", ""); err == nil {
		t.Error("no error without the token of the runners")
	}
}

// The script deletes files in its current directory: a repository which can't be cloned
// must leave the application as it is, and a machine isn't created without its environment.
func TestScriptFailures(t *testing.T) {
	script, err := os.ReadFile("../../ansible_script.sh")
	if err != nil {
		t.Fatal(err)
	}
	const git = `[ "$1" = clone ] || exit 0
[ "$2" = absent ] && { echo "fatal: s3cret" >&2; exit 128; }
mkdir -p "${3:-p}/roles/docker"`
	for name, c := range map[string]struct{ playbooks, jinjanate, want string }{
		"ok":       {"playbooks", "echo a: 1", ""},
		"clone":    {"absent", "echo a: 1", "the repository of the playbooks can't be cloned"},
		"template": {"playbooks", "echo \"'x' is undefined\" >&2; exit 1", "the template of the environment wp can't be rendered: 'x' is undefined"},
		"empty":    {"playbooks", "echo", "the template of the environment wp is empty"},
	} {
		t.Run(name, func(t *testing.T) {
			root, bin := t.TempDir(), t.TempDir()
			for f, content := range map[string]string{
				filepath.Join(bin, "git"): "#!/bin/sh\n" + git, filepath.Join(bin, "jinjanate"): "#!/bin/sh\n" + c.jinjanate,
				filepath.Join(root, "ansible_script.sh"): string(script), filepath.Join(root, "VERSION"): "1",
			} {
				if err := os.WriteFile(f, []byte(content), 0o700); err != nil { // #nosec G306 -- programs of the test
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
			p := provision()
			p.Centralized = CINone
			args, err := p.scriptArgs(filepath.Join(root, "ansible_script.sh"), c.playbooks, "root-pw", "access-pw")
			if err != nil {
				t.Fatal(err)
			}
			err = runScript(t.Context(), root, args, nil, "s3cret")
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.HasSuffix(err.Error(), c.want)) {
				t.Errorf("error = %v", err)
			}
			if _, err := os.Stat(filepath.Join(root, "VERSION")); err != nil {
				t.Error("the files of the application are deleted")
			}
			if _, err := os.Stat(filepath.Join(root, "infra-playbook")); err == nil {
				t.Error("infra-playbook is left")
			}
		})
	}
}

func TestCheckWorkDir(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"src", "old-clone/.git", "old-scion/.gitness-scion"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, allowed := range map[string]bool{"new": true, "old-clone": true, "old-scion": true, "src": false, ".": false, "..": false, "": false, "a/b": false, "/etc": false} {
		if err := checkWorkDir(root, name); (err == nil) != allowed {
			t.Errorf("%q: %v", name, err)
		}
	}
}
