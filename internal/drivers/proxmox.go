package drivers

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

func init() { Register("ProxmoxDriver", func() ProviderDriver { return proxmox{} }) }

// proxmox only has machines. A zone is a node, whose name is the key node. An image is the
// number of a template, with cloud-init and qemu-guest-agent: the agent gives the address of
// the machine. The type of a machine is its core, ram and disk in the instance_types.
//
// Proxmox VE has no API to write the script of cloud-init (a snippet): the plugin sends it
// to the node with SSH, configured by the PROXMOX_VE_SSH_* variables that it reads itself.
type proxmox struct {
	noDNS
	noRefresh
}

func proxmoxSettings() []setting {
	return []setting{
		fromEnv("proxmoxve:endpoint", "PROXMOX_VE_ENDPOINT"), fromEnv("proxmoxve:apiToken", "PROXMOX_VE_API_TOKEN"),
		value("proxmoxve:insecure", strconv.FormatBool(proxmoxInsecure())),
	}
}

// proxmoxInsecure accepts the self-signed certificate which Proxmox VE installs.
func proxmoxInsecure() bool { return py.IsTrue(py.Env("PROXMOX_VE_INSECURE", "false")) }

func (proxmox) CreateInstance(ctx context.Context, name string, environment py.Dict, region, zone, instanceType, image string, generateDNS any, rootDNSZone string) (py.Dict, error) {
	template, err := strconv.Atoi(image)
	if err != nil {
		return nil, fmt.Errorf("the image of proxmox is the number of a template, not %q", image)
	}
	run, err := machineStack(name, environment, func(p *pulumi.Context) error {
		machine, err := machineSize(ctx, "proxmox", region, zone, instanceType)
		if err != nil {
			return err
		}
		conf := map[string]string{"node": zone, "datastore": "local-lvm", "snippets_datastore": "local", "bridge": "vmbr0", "disk_interface": "scsi0"}
		for k, byDefault := range conf {
			if conf[k], err = zoneConfig(ctx, "proxmox", k, region, zone, byDefault); err != nil {
				return err
			}
		}
		script, err := userData(ctx)
		if err != nil {
			return err
		}
		node, datastore := pulumi.String(conf["node"]), pulumi.String(conf["datastore"])
		var snippet pulumi.CustomResourceState
		if err := proxmoxPlugin.register(p, "proxmoxve:index/fileLegacy:FileLegacy", "cloud-init", pulumi.Map{
			"contentType": pulumi.String("snippets"), "datastoreId": pulumi.String(conf["snippets_datastore"]), "nodeName": node,
			"sourceRaw": pulumi.Map{"fileName": pulumi.String(name + ".yml"), "data": pulumi.ToSecret(script)},
		}, &snippet); err != nil {
			return err
		}
		in := pulumi.Map{
			"name": pulumi.String(name), "nodeName": node, "onBoot": pulumi.Bool(true), "started": pulumi.Bool(true),
			"clone":  pulumi.Map{"vmId": pulumi.Int(template), "full": pulumi.Bool(true), "datastoreId": datastore},
			"agent":  pulumi.Map{"enabled": pulumi.Bool(true)},
			"cpu":    pulumi.Map{"cores": pulumi.Int(machine.cores)},
			"memory": pulumi.Map{"dedicated": pulumi.Int(machine.ram * 1024)},
			"initialization": pulumi.Map{
				"datastoreId": datastore, "userDataFileId": snippet.ID(), "ipConfigs": pulumi.Array{pulumi.Map{"ipv4": pulumi.Map{"address": pulumi.String("dhcp")}}},
			},
			"networkDevices": pulumi.Array{pulumi.Map{"bridge": pulumi.String(conf["bridge"])}},
		}
		if machine.disk > 0 { // the disk of the template is extended
			in["disks"] = pulumi.Array{pulumi.Map{"interface": pulumi.String(conf["disk_interface"]), "datastoreId": datastore, "size": pulumi.Int(machine.disk)}}
		}
		var vm struct {
			pulumi.CustomResourceState
			IPs pulumi.ArrayOutput `pulumi:"ipv4Addresses"`
		}
		if err := proxmoxPlugin.register(p, "proxmoxve:index/vmLegacy:VmLegacy", name, in, &vm); err != nil {
			return err
		}
		ip := vm.IPs.ApplyT(func(l []any) (string, error) {
			if a := proxmoxAddress(l); a != "" {
				return a, nil
			}
			return "", fmt.Errorf("no address for %s: does its template have qemu-guest-agent?", name)
		}).(pulumi.StringOutput)
		if py.IsTrue(generateDNS) {
			if err := machineRecords(ctx, p, name, environment, ip, rootDNSZone); err != nil {
				return err
			}
		}
		p.Export("public_ip", ip)
		return nil
	})
	if err != nil {
		return nil, err
	}
	run.config = append(proxmoxSettings(), cloudflareSetting()...)
	return ipOf(run.up(ctx))
}

// proxmoxAddress is the first address of the network interfaces, except the local ones.
func proxmoxAddress(interfaces []any) string {
	for _, i := range interfaces {
		for _, a := range py.AsList(i) {
			if s := py.AsStr(a); s != "" && !strings.HasPrefix(s, "127.") && !strings.HasPrefix(s, "169.254.") {
				return s
			}
		}
	}
	return ""
}

func (proxmox) GetServerState(server py.Dict) string {
	return instanceState(map[string]string{"running": "running", "stopped": "stopped"}, server)
}

func proxmoxREST(ctx context.Context, method, path string, body any) (py.Dict, error) {
	endpoint, err := projectFromEnv("PROXMOX_VE_ENDPOINT")
	if err != nil {
		return nil, err
	}
	token, err := projectFromEnv("PROXMOX_VE_API_TOKEN")
	if err != nil {
		return nil, err
	}
	client := httpClient()
	if t, ok := client.Transport.(*http.Transport); ok && proxmoxInsecure() {
		t = t.Clone()
		t.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // #nosec G402 -- asked by PROXMOX_VE_INSECURE, only for this server
		t.DisableKeepAlives = true
		client.Transport = t
	}
	return restWith(ctx, client, "proxmox", method, strings.TrimRight(endpoint, "/")+"/api2/json"+path, map[string]string{"Authorization": "PVEAPIToken=" + token}, body)
}

func (proxmox) GetVirtualMachine(ctx context.Context, _, _, name string) (py.Dict, error) {
	res, err := proxmoxREST(ctx, http.MethodGet, "/cluster/resources?type=vm", nil)
	if err != nil {
		return nil, err
	}
	for _, v := range py.AsList(res["data"]) {
		if vm := py.AsDict(v); vm["name"] == name && vm["type"] == "qemu" {
			return py.Dict{"id": py.AsStr(vm["node"]) + "/qemu/" + py.Str(vm["vmid"]), "state": vm["status"]}, nil
		}
	}
	return nil, nil
}

func (proxmox) UpdateVirtualMachineStatus(ctx context.Context, _, _ string, id any, action string) error {
	logger.Infof(ctx, "[ProxmoxDriver][update_virtual_machine_status] Updating instance %s status with action %s", py.Str(id), action)
	verb, ok := map[string]string{"poweroff": "shutdown", "reboot": "reboot", "poweron": "start"}[action]
	if !ok {
		return nil
	}
	form := url.Values{}
	if verb == "shutdown" { // stopped when the system doesn't answer
		form.Set("forceStop", "1")
	}
	_, err := proxmoxREST(ctx, http.MethodPost, "/nodes/"+py.Str(id)+"/status/"+verb, form)
	return err
}

var errNoStorage = errs.New(http.StatusNotImplemented, "storage_not_supported", "Proxmox VE has no buckets and no registries")

func (proxmox) CreateBucket(context.Context, string, string, string, string) (py.Dict, error) {
	return nil, errNoStorage
}

func (proxmox) UpdateBucketCredentials(context.Context, *models.Bucket) (py.Dict, error) {
	return nil, errNoStorage
}

func (proxmox) DeleteBucket(context.Context, *models.Bucket, string) error { return errNoStorage }

func (proxmox) CreateRegistry(context.Context, string, string, string, string) (py.Dict, error) {
	return nil, errNoStorage
}

func (proxmox) UpdateRegistryCredentials(context.Context, *models.Registry) (py.Dict, error) {
	return nil, errNoStorage
}

func (proxmox) DeleteRegistry(context.Context, *models.Registry, string) error { return errNoStorage }

func (proxmox) CloudInitScript() string { return "cloud-init.yml" }
