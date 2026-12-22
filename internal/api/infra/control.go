package infra

import (
	"net"
	"net/netip"
	"strings"

	"cwcloud-api/internal/infra"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

// trustedProxies are the peers whose X-Forwarded-For is believed, "*" for any of them.
// It's the variable of uvicorn, which some deployments set.
var trustedProxies = strings.Split(py.Env("FORWARDED_ALLOW_IPS", "127.0.0.1"), ",")

func trustedProxy(host string) bool {
	ip, err := netip.ParseAddr(host)
	for _, t := range trustedProxies {
		t = strings.TrimSpace(t)
		if network, e := netip.ParsePrefix(t); e == nil && err == nil && network.Masked().Contains(ip) {
			return true
		}
		if other, e := netip.ParseAddr(t); t == "*" || t == host || e == nil && err == nil && other == ip {
			return true
		}
	}
	return false
}

// peer is the address of the caller, or the nearest one behind the trusted proxies.
func peer(remote string, forwarded []string) string {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	if len(forwarded) == 0 || !trustedProxy(host) {
		return host
	}
	hops := strings.Split(strings.Join(forwarded, ","), ",")
	for n := len(hops) - 1; n >= 0; n-- {
		hop := strings.TrimSpace(hops[n])
		if h, _, err := net.SplitHostPort(hop); err == nil {
			hop = h
		}
		if n == 0 || !trustedProxy(hop) {
			if hop == "" {
				return host
			}
			return hop
		}
	}
	return host
}

// clientIPs are the addresses the caller may have: its own one, and what the proxies say.
func clientIPs(c *web.Ctx) []any {
	header := func(name string) any {
		if v := c.R.Header.Values(name); len(v) > 0 {
			return v[0]
		}
		return nil
	}
	return []any{peer(c.R.RemoteAddr, c.R.Header.Values("X-Forwarded-For")), header("X-Forwarded-For"), header("X-Real-IP")}
}

// bootingInstance is the instance of the path, for the endpoints called by the machine
// itself when it boots: it's recognized by its address, or trusted is true.
func bootingInstance(c *web.Ctx, trusted func(i *models.Instance) bool, before func(i *models.Instance)) (*models.Instance, *web.Response) {
	id, _ := infra.ParseID(c.Str("instance_id"))
	i, err := infra.InstanceByID(c.Context(), id)
	if err != nil {
		return nil, failed(c, err)
	}
	if i == nil {
		return nil, refuse(c, 404, "No server found with this name", "")
	}
	if before != nil {
		before(i)
	}
	if trusted != nil && trusted(i) {
		return i, nil
	}
	ips := clientIPs(c)
	for _, ip := range ips {
		if py.IsNotEmpty(ip) && ip == any(py.Val(i.IPAddress)) {
			return i, nil
		}
	}
	logger.Errorf(c.Context(), "[api_control] %s instance 403: not the expected instance_ip = %s not in client_ips = %s",
		strings.ToLower(c.R.Method), py.Str(i.IPAddress), py.Str(ips))
	return nil, refuse(c, 403, "Access denied for this ip address", "")
}

// machineOf is the machine of a booting instance.
func machineOf(c *web.Ctx, i *models.Instance) (py.Dict, *web.Response) {
	server, err := infra.VirtualMachine(c.Context(), i, infra.HashedName(i))
	if err != nil {
		return nil, failed(c, err)
	}
	if len(server) == 0 {
		return nil, refuse(c, 404, "No server found with this name", "")
	}
	return server, nil
}

func handleInstanceErrorCreation(c *web.Ctx) web.Response {
	i, refused := bootingInstance(c, nil, func(i *models.Instance) {
		logger.Errorf(c.Context(), "[api_control] Cloud init failed for instance #%d: %s", i.ID, py.Str(c.Payload()["error"]))
	})
	if refused != nil {
		return *refused
	}
	server, refused := machineOf(c, i)
	if refused != nil {
		return *refused
	}
	if state := py.Str(server["state"]); state != "running" && state != "stopped" {
		return c.KO(404, "You can't delete the instance while it is "+state, "")
	}
	if err := infra.DropFailedInstance(c.Context(), i); err != nil {
		return c.Err(err)
	}
	return done(200, "instance successfully deleted", "instance_deleted")
}

func updateInstance(c *web.Ctx) web.Response {
	i, refused := bootingInstance(c, func(i *models.Instance) bool {
		// the owner or an administrator
		return c.User != nil && (i.UserID != nil && c.User.ID == *i.UserID || py.IsTrue(c.User.IsAdmin))
	}, nil)
	if refused != nil {
		return *refused
	}
	server, refused := machineOf(c, i)
	if refused != nil {
		return *refused
	}
	if c.Payload()["status"] != "activate" {
		return c.KO(400, "This action doesn't exist", "")
	}
	if py.Val(i.Status) == "active" {
		return c.KO(400, "instance already active", "")
	}
	if err := infra.UpdateStatus(c.Context(), i, server["id"], "activate"); err != nil {
		return c.Err(err)
	}
	return done(200, "instance successfully updated", "instance_updated")
}
