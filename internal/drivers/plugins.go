package drivers

import (
	"context"
	"slices"
	"sync"

	"github.com/pulumi/pulumi/sdk/v3/go/auto"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

// The plugins of the providers weigh hundreds of megabytes: they aren't in the image. The
// API downloads those of the drivers of cloud_environments.yml in the background of its
// startup. Pulumi downloads by itself, at the first use, the one which is still missing.
//
// A volume on /root/.pulumi/plugins keeps them between two containers.

var driverPlugins = map[string][]plugin{
	"AlibabaDriver":    {alibabaPlugin},
	"AwsDriver":        {awsPlugin},
	"AzureDriver":      {azurePlugin},
	"CloudflareDriver": {cloudflarePlugin},
	"ExoscaleDriver":   {exoscalePlugin, awsPlugin},
	"GcpDriver":        {gcpPlugin},
	"IonosDriver":      {ionosPlugin},
	"OvhDriver":        {openstackPlugin, ovhPlugin},
	"ProxmoxDriver":    {proxmoxPlugin},
	"ScalewayDriver":   {scalewayPlugin},
}

// configuredPlugins is the plugins of the drivers of the providers and of the DNS zones.
func configuredPlugins() ([]plugin, error) {
	c, err := config.Cloud()
	if err != nil {
		return nil, err
	}
	var out []plugin
	for _, section := range []string{"providers", "dns_zones"} {
		for _, item := range py.AsList(c[section]) {
			d := py.AsDict(item)
			name := d["driver"]
			if py.IsEmpty(name) {
				name = d["strategy"]
			}
			for _, p := range driverPlugins[driverName(name)] {
				if !slices.Contains(out, p) {
					out = append(out, p)
				}
			}
		}
	}
	return out, nil
}

// StartPlugins downloads the missing plugins in the background, unless
// PULUMI_PLUGINS_PRELOAD is false.
func StartPlugins(ctx context.Context) {
	if !py.IsTrue(py.Env("PULUMI_PLUGINS_PRELOAD", "true")) {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.Warnf(ctx, "[pulumi_plugins] unexpected panic (ignored): %v", r)
			}
		}()
		plugins, err := configuredPlugins()
		if err != nil {
			logger.Warnf(ctx, "[pulumi_plugins] the drivers can't be read (ignored): %v", err)
			return
		}
		installPlugins(ctx, plugins)
	}()
}

func installPlugins(ctx context.Context, plugins []plugin) {
	if len(plugins) == 0 {
		return
	}
	cmd, err := auto.NewPulumiCommand(nil)
	if err != nil {
		logger.Warnf(ctx, "[pulumi_plugins] pulumi can't be run (ignored): %v", err)
		return
	}
	slots := make(chan struct{}, 3)
	var wait sync.WaitGroup
	for _, p := range plugins {
		wait.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if _, stderr, _, err := cmd.Run(ctx, ".", nil, nil, nil, nil, p.installArgs()...); err != nil {
				logger.Warnf(ctx, "[pulumi_plugins] %s %s can't be downloaded now, it will be at its first use: %v: %s", p.name, p.version, err, stderr)
				return
			}
			logger.Infof(ctx, "[pulumi_plugins] %s %s is ready", p.name, p.version)
		})
	}
	wait.Wait()
}

func (p plugin) installArgs() []string {
	args := []string{"plugin", "install", "resource", p.name, p.version, "--exact"}
	if p.url != "" {
		args = append(args, "--server", p.url)
	}
	return args
}
