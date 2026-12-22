package infra

import (
	"context"
	"fmt"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/drivers"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/provider"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

// InstanceByID is an instance which isn't deleted, nil when there's none.
func InstanceByID(ctx context.Context, id int64) (*models.Instance, error) {
	return db.First[models.Instance](ctx, "WHERE id = $1 AND status != 'deleted'", id)
}

// HashedName is the name of the machine of an instance.
func HashedName(i *models.Instance) string { return util.Rehash(py.Str(i.Name), i.Hash) }

// VirtualMachine is the machine on the provider, nil when there's none.
func VirtualMachine(ctx context.Context, i *models.Instance, hashedName string) (py.Dict, error) {
	d, err := provider.Driver(py.Val(i.Provider))
	if err != nil {
		return nil, err
	}
	return d.GetVirtualMachine(ctx, py.Val(i.Region), py.Val(i.Zone), hashedName)
}

// ServerState is running, stopped, starting, stopping or rebooting.
func ServerState(i *models.Instance, server py.Dict) (string, error) {
	d, err := provider.Driver(py.Val(i.Provider))
	if err != nil {
		return "", err
	}
	return d.GetServerState(server), nil
}

// CheckNewInstance refuses a second instance of that name.
func CheckNewInstance(ctx context.Context, userID int64, name string) error {
	n, err := db.Count[models.Instance](ctx, "WHERE user_id = $1 AND name = $2 AND status != 'deleted'", userID, name)
	if err == nil && n > 0 {
		return errs.New(409, "instance_exists", "instance already exists")
	}
	return err
}

// RefreshInstance reads the type and the address of the machine.
func RefreshInstance(ctx context.Context, i *models.Instance, hashedName string) error {
	d, err := provider.Driver(py.Val(i.Provider))
	if err != nil {
		return err
	}
	env, err := environmentOf(ctx, i)
	if err != nil {
		return err
	}
	dump, err := db.Alchemy(ctx, env)
	if err != nil {
		return err
	}
	r, err := d.RefreshInstance(ctx, hashedName, dump, py.Val(i.Region), py.Val(i.Zone))
	if err != nil {
		return err
	}
	t, typed := r["type"]
	ip, located := r["ip"]
	if !typed || !located {
		return nil
	}
	return set[models.Instance](ctx, i.ID, py.Dict{"modification_date": py.NowISO(), "type": text(t), "ip_address": text(ip)})
}

func environmentOf(ctx context.Context, i *models.Instance) (*models.Environment, error) {
	if i.EnvironmentID == nil {
		return nil, nil
	}
	return db.First[models.Environment](ctx, "WHERE id = $1", *i.EnvironmentID)
}

var statusOf = map[string]string{"poweroff": "poweredoff", "poweron": "active", "reboot": "active", "activate": "active", "delete": "deleted"}

// UpdateStatus runs the action on the machine and saves the new status.
func UpdateStatus(ctx context.Context, i *models.Instance, serverID any, action string) error {
	if action != "activate" && action != "delete" {
		d, err := provider.Driver(py.Val(i.Provider))
		if err != nil {
			return err
		}
		if err := d.UpdateVirtualMachineStatus(ctx, py.Val(i.Region), py.Val(i.Zone), serverID, action); err != nil {
			return err
		}
	}
	return set[models.Instance](ctx, i.ID, py.Dict{"status": statusOf[action], "modification_date": py.NowISO()})
}

// destroy removes the machine and its DNS records, in the background.
func destroy(ctx context.Context, i *models.Instance) {
	env, err := environmentOf(ctx, i)
	if err != nil || env == nil {
		// the stack is named after the environment
		logger.Warnf(ctx, "[delete_instance] the machine of the instance #%d can't be deleted without its environment: %v", i.ID, err)
		return
	}
	stack, project := HashedName(i), py.Str(env.Path)
	Go(ctx, "delete_instance", func(ctx context.Context) error {
		retry(ctx, "delete_instance", fmt.Sprintf("instanceName = %s, environment = %s", py.Str(i.Name), project), func() error {
			return drivers.DestroyStack(ctx, stack, project)
		})
		return nil
	})
}

// deleteRunner removes the GitLab runner of the machine from the project.
func deleteRunner(ctx context.Context, i *models.Instance) error {
	if i.ProjectID == nil {
		return nil
	}
	p, err := db.First[models.Project](ctx, "WHERE id = $1", *i.ProjectID)
	if err != nil || p == nil {
		return err
	}
	runners, err := gitlab.ProjectRunners(ctx, p.ID, py.Val(p.GitlabHost), py.Val(p.AccessToken))
	if err != nil {
		if _, ok := errs.As(err); !ok {
			return err
		}
		logger.Warnf(ctx, "[instance] the runners of the project #%d can't be read: %v", p.ID, err)
		return nil
	}
	for _, r := range runners {
		if r := py.AsDict(r); r != nil && i.IPAddress != nil && r["ip_address"] == *i.IPAddress {
			return gitlab.DeleteRunner(ctx, r["id"], py.Val(p.GitlabHost), py.Val(p.AccessToken))
		}
	}
	return nil
}

// RemoveInstance deletes the machine and its runner.
func RemoveInstance(ctx context.Context, i *models.Instance) error {
	server, err := VirtualMachine(ctx, i, HashedName(i))
	if err != nil {
		logger.Warnf(ctx, "[remove_instance] unexpected error (get_virtual_machine) : %v", err)
	}
	serverID := any("none")
	if len(server) > 0 {
		serverID = server["id"]
		state, err := ServerState(i, server)
		if err != nil {
			return err
		}
		if state != "running" && state != "stopped" {
			return errs.New(400, "can_not_delete_instance_while_running_or_stopped", "You can't delete the instance while it is not running or stopped")
		}
	}
	destroy(ctx, i)
	if err := deleteRunner(ctx, i); err != nil {
		return err
	}
	return UpdateStatus(ctx, i, serverID, "delete")
}

// DropFailedInstance deletes an instance whose first boot failed.
func DropFailedInstance(ctx context.Context, i *models.Instance) error {
	destroy(ctx, i)
	if err := deleteRunner(ctx, i); err != nil {
		return err
	}
	return set[models.Instance](ctx, i.ID, py.Dict{"status": "deleted"})
}
