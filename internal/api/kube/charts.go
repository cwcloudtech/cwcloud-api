package kube

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/jinja"
	"cwcloud-api/internal/k8s"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/pyyaml"
	"cwcloud-api/internal/templates"
	"cwcloud-api/internal/util"
)

var (
	chartsPath = py.Env("LOCAL_CLONE_CHARTS_PATH", "/cloned_charts")

	errSettings = errors.New("One or more required environment variables are missing.")
)

const externalChart = "external-chart.yaml"

// pushCharts commits the charts of the environment, its values and its documentation in
// the repository of the project.
func pushCharts(ctx context.Context, project *models.Project, env *models.Environment, d *models.Deployment, args any) error {
	if gitlab.Token == "" || gitlab.Username == "" || chartsPath == "" || gitlab.HelmChartsRepoURL == "" {
		return errSettings
	}
	if env.EnvironmentTemplate == nil || env.DocTemplate == nil {
		return &jinja.Error{Class: "TemplateError", Msg: "the environment has no template"}
	}
	charts, external := util.SplitList(env.Roles), util.SplitList(env.ExternalRoles)
	root, err := cloneCharts(ctx, project.ID, charts)
	if root != "" {
		defer os.RemoveAll(root)
	}
	var files []gitlab.File
	if err == nil {
		files, charts, external, err = readCharts(root, charts, external)
	}
	// the templates are rendered even so: an invalid one fails the request
	name := namespaceOf(d)
	src, readErr := templates.Read("kubernetes/app/Chart.yaml.j2")
	if readErr != nil {
		return readErr
	}
	for _, t := range []struct {
		path, src string
		vars      py.Obj
	}{
		{"/Chart.yaml", src, py.Obj{{K: "name", V: d.Name}, {K: "dependencies", V: charts}, {K: "external_dependencies", V: external}}},
		{"/values.yaml", *env.EnvironmentTemplate, py.Obj{{K: "env_hashed_name", V: name}, {K: "environment", V: env.Name}, {K: "args", V: args}}},
		{"/README.md", *env.DocTemplate, py.Obj{{K: "name", V: name}, {K: "deployment_name", V: d.Name}, {K: "dependencies", V: charts}, {K: "external_dependencies", V: external}, {K: "args", V: args}}},
	} {
		content, renderErr := jinja.RenderOrdered(t.src, t.vars)
		if renderErr != nil {
			var e *jinja.Error
			if errors.As(renderErr, &e) && strings.HasPrefix(e.Class, "Template") || err == nil {
				err = renderErr
			}
			continue
		}
		files = append(files, gitlab.File{Path: t.path, Content: content})
	}
	if err != nil {
		return err
	}
	return gitlab.PushFiles(ctx, files, project.ID, "main", "Added Manifest", py.Val(project.AccessToken), py.Val(project.GitlabHost))
}

// cloneCharts clones the repository of the charts, and keeps the selected ones.
func cloneCharts(ctx context.Context, projectID int64, charts []any) (string, error) {
	if err := os.MkdirAll(filepath.Dir(chartsPath), 0o750); err != nil {
		return "", err
	}
	root, err := os.MkdirTemp(filepath.Dir(chartsPath), fmt.Sprintf("%s_%d_", filepath.Base(chartsPath), projectID))
	if err != nil {
		return "", err
	}
	remote := "https://" + gitlab.Username + ":" + gitlab.Token + "@" + strings.ReplaceAll(gitlab.HelmChartsRepoURL, "https://", "")
	cmd := exec.CommandContext(ctx, "git", "clone", "--quiet", "--branch", "main", "--", remote, root) // #nosec G204 -- the repository is set by the operator
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return root, fmt.Errorf("git clone: %w: %s", err, strings.ReplaceAll(string(out), gitlab.Token, "***"))
	}
	entries, err := os.ReadDir(filepath.Join(root, "charts"))
	if err != nil {
		return root, err
	}
	for _, e := range entries {
		if !slices.Contains(charts, any(e.Name())) {
			if err := os.RemoveAll(filepath.Join(root, "charts", e.Name())); err != nil {
				return root, err
			}
		}
	}
	return root, nil
}

// readCharts reads the files of the charts. One which only describes an external chart
// is a dependency of another repository instead.
func readCharts(root string, charts, external []any) ([]gitlab.File, []any, []any, error) {
	files := []gitlab.File{}
	charts = slices.Clone(charts)
	// a link of the repository can't lead to the files of the server
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, nil, nil, err
	}
	defer dir.Close()
	err = filepath.WalkDir(filepath.Join(root, "charts"), func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if e.IsDir() {
			b, err := dir.ReadFile(filepath.Join(name, externalChart))
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			v, err := pyyaml.Load(b)
			if err != nil {
				return err
			}
			chart := py.Obj{}
			for _, k := range []string{"name", "version", "repository"} {
				s, ok := k8s.At(v, k).(string)
				if !ok {
					return fmt.Errorf("%s: %s must be a text", externalChart, k)
				}
				chart = append(chart, py.KV{K: k, V: s})
			}
			external = append(external, chart)
			if i := slices.Index(charts, any(e.Name())); i >= 0 {
				charts = slices.Delete(charts, i, i+1)
			}
			return nil
		}
		if _, err := dir.Stat(filepath.Join(filepath.Dir(name), externalChart)); err == nil {
			return nil
		}
		if info, err := dir.Stat(name); err != nil {
			return err
		} else if info.IsDir() {
			return nil
		}
		b, err := dir.ReadFile(name)
		if err != nil {
			return err
		}
		if !utf8.Valid(b) {
			return fmt.Errorf("%s isn't a text file", e.Name())
		}
		files = append(files, gitlab.File{Path: strings.TrimPrefix(path, root), Content: string(b)})
		return nil
	})
	return files, charts, external, err
}
