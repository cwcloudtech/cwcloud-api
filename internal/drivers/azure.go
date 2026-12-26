package drivers

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

func init() { Register("AzureDriver", func() ProviderDriver { return azure{} }) }

// azure creates everything in the resource group AZURE_RESOURCE_GROUP_NAME. A zone needs
// the keys subnet ("network/subnet", or its full id) and sg (the security group).
type azure struct {
	noDNS
	noRefresh
	stackStorage
}

const azureAPI = "https://management.azure.com"

func azureSettings(region string) []setting {
	return []setting{
		fromEnv("azure-native:clientId", "AZURE_CLIENT_ID"), fromEnv("azure-native:clientSecret", "AZURE_CLIENT_SECRET"),
		fromEnv("azure-native:tenantId", "AZURE_TENANT_ID"), fromEnv("azure-native:subscriptionId", "AZURE_SUBSCRIPTION_ID"),
		value("azure-native:location", region),
	}
}

func azureGroup() (string, error) { return projectFromEnv("AZURE_RESOURCE_GROUP_NAME") }

// azureID is the full id of a resource of the group: Microsoft.Compute/images/debian.
func azureID(path string) (string, error) {
	if strings.HasPrefix(path, "/") {
		return path, nil
	}
	subscription, err := projectFromEnv("AZURE_SUBSCRIPTION_ID")
	if err != nil {
		return "", err
	}
	group, err := azureGroup()
	return "/subscriptions/" + subscription + "/resourceGroups/" + group + "/providers/" + path, err
}

// azureImage is an image of the marketplace (publisher:offer:sku:version), or one of the group.
func azureImage(image string) (pulumi.Map, error) {
	if s := strings.Split(image, ":"); len(s) == 4 {
		return pulumi.Map{"publisher": pulumi.String(s[0]), "offer": pulumi.String(s[1]), "sku": pulumi.String(s[2]), "version": pulumi.String(s[3])}, nil
	}
	if !strings.HasPrefix(image, "/") {
		image = "Microsoft.Compute/images/" + image
	}
	id, err := azureID(image)
	return pulumi.Map{"id": pulumi.String(id)}, err
}

// azureNetwork is the ids of the subnet and of the security group of a zone.
func azureNetwork(ctx context.Context, region, zone string) (subnet, group string, err error) {
	if subnet, err = zoneConfig(ctx, "azure", "subnet", region, zone, ""); err != nil {
		return "", "", err
	}
	if group, err = zoneConfig(ctx, "azure", "sg", region, zone, ""); err != nil {
		return "", "", err
	}
	if network, name, ok := strings.Cut(subnet, "/"); ok && network != "" {
		subnet = "Microsoft.Network/virtualNetworks/" + network + "/subnets/" + name
	}
	if !strings.HasPrefix(group, "/") {
		group = "Microsoft.Network/networkSecurityGroups/" + group
	}
	if subnet, err = azureID(subnet); err != nil {
		return "", "", err
	}
	group, err = azureID(group)
	return subnet, group, err
}

func (azure) CreateInstance(ctx context.Context, name string, environment py.Dict, region, zone, instanceType, image string, generateDNS any, rootDNSZone string) (py.Dict, error) {
	run, err := machineStack(name, environment, func(p *pulumi.Context) error {
		group, err := azureGroup()
		if err != nil {
			return err
		}
		subnet, securityGroup, err := azureNetwork(ctx, region, zone)
		if err != nil {
			return err
		}
		reference, err := azureImage(image)
		if err != nil {
			return err
		}
		script, err := userData(ctx)
		if err != nil {
			return err
		}
		location, resourceGroup := pulumi.String(region), pulumi.String(group)
		var ip struct {
			pulumi.CustomResourceState
			Address pulumi.StringOutput `pulumi:"ipAddress"`
		}
		if err := azurePlugin.register(p, "azure-native:network:PublicIPAddress", "public-ip", pulumi.Map{
			"publicIpAddressName": pulumi.String(name + "-ip"), "resourceGroupName": resourceGroup, "location": location,
			"publicIPAllocationMethod": pulumi.String("Static"), "sku": pulumi.Map{"name": pulumi.String("Standard")},
		}, &ip); err != nil {
			return err
		}
		var card pulumi.CustomResourceState
		if err := azurePlugin.register(p, "azure-native:network:NetworkInterface", "network-interface", pulumi.Map{
			"networkInterfaceName": pulumi.String(name + "-nic"), "resourceGroupName": resourceGroup, "location": location,
			"networkSecurityGroup": pulumi.Map{"id": pulumi.String(securityGroup)},
			"ipConfigurations": pulumi.Array{pulumi.Map{
				"name": pulumi.String("main"), "privateIPAllocationMethod": pulumi.String("Dynamic"),
				"subnet": pulumi.Map{"id": pulumi.String(subnet)}, "publicIPAddress": pulumi.Map{"id": ip.ID()},
			}},
		}, &card); err != nil {
			return err
		}
		machine := pulumi.Map{
			"vmName": pulumi.String(name), "resourceGroupName": resourceGroup, "location": location,
			"hardwareProfile": pulumi.Map{"vmSize": pulumi.String(instanceType)},
			"networkProfile":  pulumi.Map{"networkInterfaces": pulumi.Array{pulumi.Map{"id": card.ID(), "primary": pulumi.Bool(true)}}},
			// Azure wants an account: nobody knows its password, the playbooks create the accounts
			"osProfile": pulumi.Map{
				"computerName": pulumi.String(name), "adminUsername": pulumi.String("cloud"), "adminPassword": pulumi.ToSecret(pulumi.String("Aa1-" + util.RandomBytes(32))),
				"linuxConfiguration": pulumi.Map{"disablePasswordAuthentication": pulumi.Bool(false)},
				"customData":         pulumi.ToSecret(pulumi.String(base64.StdEncoding.EncodeToString([]byte(script)))),
			},
			"storageProfile": pulumi.Map{
				"imageReference": reference,
				"osDisk": pulumi.Map{
					"name": pulumi.String(name + "-disk"), "caching": pulumi.String("ReadWrite"), "createOption": pulumi.String("FromImage"),
					"deleteOption": pulumi.String("Delete"), "managedDisk": pulumi.Map{"storageAccountType": pulumi.String("StandardSSD_LRS")},
				},
			},
		}
		if leadingInt(zone) > 0 { // an availability zone
			machine["zones"] = strs(zone)
		}
		if err := azurePlugin.register(p, "azure-native:compute:VirtualMachine", name, machine, nil); err != nil {
			return err
		}
		if py.IsTrue(generateDNS) {
			if err := machineRecords(ctx, p, name, environment, ip.Address, rootDNSZone); err != nil {
				return err
			}
		}
		p.Export("public_ip", ip.Address)
		return nil
	})
	if err != nil {
		return nil, err
	}
	run.config = append(azureSettings(region), cloudflareSetting()...)
	return ipOf(run.up(ctx))
}

func (azure) GetServerState(server py.Dict) string {
	return instanceState(map[string]string{
		"running": "running", "starting": "starting", "stopping": "stopping", "stopped": "stopped", "deallocating": "stopping", "deallocated": "stopped",
	}, server)
}

// azureREST calls the API of Azure on a resource, given by its id.
func azureREST(ctx context.Context, method, id, version, query string, body any) (py.Dict, error) {
	tenant, err := projectFromEnv("AZURE_TENANT_ID")
	if err != nil {
		return nil, err
	}
	t, err := rest(ctx, "azure", http.MethodPost, "https://login.microsoftonline.com/"+url.PathEscape(tenant)+"/oauth2/v2.0/token", nil, url.Values{
		"grant_type": {"client_credentials"}, "client_id": {py.Env("AZURE_CLIENT_ID", "")}, "client_secret": {py.Env("AZURE_CLIENT_SECRET", "")}, "scope": {azureAPI + "/.default"},
	})
	if err != nil {
		return nil, err
	}
	return rest(ctx, "azure", method, azureAPI+id+"?api-version="+version+query, map[string]string{"Authorization": "Bearer " + py.AsStr(t["access_token"])}, body)
}

const azureCompute = "2024-07-01"

func (azure) GetVirtualMachine(ctx context.Context, _, _, name string) (py.Dict, error) {
	id, err := azureID("Microsoft.Compute/virtualMachines/" + url.PathEscape(name))
	if err != nil {
		return nil, err
	}
	vm, err := azureREST(ctx, http.MethodGet, id, azureCompute, "&$expand=instanceView", nil)
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	server := py.Dict{"id": id, "state": nil}
	for _, s := range py.AsList(at(vm, "properties", "instanceView", "statuses")) {
		if state, ok := strings.CutPrefix(py.AsStr(at(s, "code")), "PowerState/"); ok {
			server["state"] = state
		}
	}
	return server, nil
}

func (azure) UpdateVirtualMachineStatus(ctx context.Context, _, _ string, id any, action string) error {
	logger.Infof(ctx, "[AzureDriver][update_virtual_machine_status] Updating instance %s status with action %s", py.Str(id), action)
	// a machine which is only powered off is still billed by Azure
	verb, ok := map[string]string{"poweroff": "deallocate", "reboot": "restart", "poweron": "start"}[action]
	if !ok {
		return nil
	}
	_, err := azureREST(ctx, http.MethodPost, py.Str(id)+"/"+verb, azureCompute, "", nil)
	return err
}

// azureName is the name of a storage account or of a registry: only letters and digits,
// unique among all the customers of Azure.
func azureName(name string, limit int) string {
	short := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, strings.ToLower(name))
	sum := sha256.Sum256([]byte(name))
	return short[:min(len(short), limit-8)] + hex.EncodeToString(sum[:4])
}

func azureAccount(name string) string  { return azureName(name, 24) }
func azureRegistry(name string) string { return azureName(name, 50) }

const (
	azureStorage   = "2023-05-01"
	azureContainer = "2023-07-01"
)

// A bucket is a container in a storage account of its own: the keys of Azure are those of
// an account. The access key is the name of the account.
func (azure) CreateBucket(ctx context.Context, email, name, region, bucketType string) (py.Dict, error) {
	group, err := azureGroup()
	if err != nil {
		return nil, err
	}
	account, public := azureAccount(name), bucketType != "private"
	if _, err := userStack(name, email, func(p *pulumi.Context) error {
		var a pulumi.CustomResourceState
		if err := azurePlugin.register(p, "azure-native:storage:StorageAccount", name, pulumi.Map{
			"accountName": pulumi.String(account), "resourceGroupName": pulumi.String(group), "location": pulumi.String(region),
			"kind": pulumi.String("StorageV2"), "sku": pulumi.Map{"name": pulumi.String("Standard_LRS")},
			"allowBlobPublicAccess": pulumi.Bool(public), "enableHttpsTrafficOnly": pulumi.Bool(true), "minimumTlsVersion": pulumi.String("TLS1_2"),
		}, &a); err != nil {
			return err
		}
		access := "None"
		if public {
			access = "Blob"
		}
		return azurePlugin.register(p, "azure-native:storage:BlobContainer", name, pulumi.Map{
			"accountName": pulumi.String(account), "resourceGroupName": pulumi.String(group), "containerName": pulumi.String(name), "publicAccess": pulumi.String(access),
		}, nil, pulumi.DependsOn([]pulumi.Resource{&a}))
	}, azureSettings(region)...).up(ctx); err != nil {
		return nil, err
	}
	k, err := azureAccountKey(ctx, account, "listKeys", nil)
	if err != nil {
		return nil, err
	}
	k["endpoint"], k["status"] = "https://"+account+".blob.core.windows.net/"+name, "active"
	return k, nil
}

func azureAccountKey(ctx context.Context, account, verb string, body any) (py.Dict, error) {
	id, err := azureID("Microsoft.Storage/storageAccounts/" + account)
	if err != nil {
		return nil, err
	}
	res, err := azureREST(ctx, http.MethodPost, id+"/"+verb, azureStorage, "", body)
	if err != nil {
		return nil, err
	}
	return keys(account, firstItem(res["keys"])["value"])
}

func (azure) UpdateBucketCredentials(ctx context.Context, b *models.Bucket) (py.Dict, error) {
	return azureAccountKey(ctx, azureAccount(bucketName(b)), "regenerateKey", py.Dict{"keyName": "key1"})
}

// The public registries need the Standard offer, for the pulls without any account.
func (azure) CreateRegistry(ctx context.Context, email, name, region, registryType string) (py.Dict, error) {
	group, err := azureGroup()
	if err != nil {
		return nil, err
	}
	registry := azureRegistry(name)
	out, err := userStack(name, email, func(p *pulumi.Context) error {
		offer, public := "Basic", registryType != "private"
		if public {
			offer = "Standard"
		}
		var r struct {
			pulumi.CustomResourceState
			Server pulumi.StringOutput `pulumi:"loginServer"`
		}
		if err := azurePlugin.register(p, "azure-native:containerregistry:Registry", name, pulumi.Map{
			"registryName": pulumi.String(registry), "resourceGroupName": pulumi.String(group), "location": pulumi.String(region),
			"adminUserEnabled": pulumi.Bool(true), "anonymousPullEnabled": pulumi.Bool(public), "sku": pulumi.Map{"name": pulumi.String(offer)},
		}, &r); err != nil {
			return err
		}
		p.Export("endpoint", r.Server)
		return nil
	}, azureSettings(region)...).up(ctx)
	if err != nil {
		return nil, err
	}
	endpoint, err := output(out, "endpoint")
	if err != nil {
		return nil, err
	}
	k, err := azureRegistryKey(ctx, registry, "listCredentials", nil)
	if err != nil {
		return nil, err
	}
	k["endpoint"], k["status"] = endpoint, "active"
	return k, nil
}

func azureRegistryKey(ctx context.Context, registry, verb string, body any) (py.Dict, error) {
	id, err := azureID("Microsoft.ContainerRegistry/registries/" + registry)
	if err != nil {
		return nil, err
	}
	res, err := azureREST(ctx, http.MethodPost, id+"/"+verb, azureContainer, "", body)
	if err != nil {
		return nil, err
	}
	return keys(res["username"], firstItem(res["passwords"])["value"])
}

func (azure) UpdateRegistryCredentials(ctx context.Context, r *models.Registry) (py.Dict, error) {
	return azureRegistryKey(ctx, azureRegistry(registryName(r)), "regenerateCredential", py.Dict{"name": "password"})
}

func (azure) CloudInitScript() string { return "cloud-init.yml" }
