package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alecthomas/kong"
	"github.com/nebularg/pia-tools/internal/pia"
)

type CLI struct {
	IfName   string `short:"i" aliases:"ifname" default:"pia" help:"Name of WireGuard interface, used to determine cache filename."`
	Username string `short:"u" name:"username" env:"PIA_USERNAME" help:"PIA username (required if token expired)."`
	Password string `short:"p" name:"password" env:"PIA_PASSWORD" help:"PIA password (required if token expired)."`

	Refresh bool `short:"r" name:"refresh" help:"Refresh the cached port assignment, requesting a new one if missing or expired."`

	ScriptDir string `short:"s" name:"script-dir" env:"PF_SCRIPT_DIR" type:"existingdir" help:"Directory of executables to run, in name order, after the port is bound, with tunnel and port forward details in PIA_* environment variables."`

	RunScripts bool `name:"run-scripts" help:"Only run the scripts in --script-dir, reporting the port as changed, without contacting PIA or updating the cache."`
	Port       *int `name:"port" help:"Port to give the scripts with --run-scripts, instead of the cached port."`

	CacheDir string `short:"c" aliases:"cachedir" default:"/var/cache/pia" help:"Directory in which to store security-sensitive cache files."`
}

func (c *CLI) AfterApply() error {
	if c.Port != nil {
		if !c.RunScripts {
			return errors.New("--port requires --run-scripts")
		}
		if *c.Port < 1 || *c.Port > 65535 {
			return errors.New("--port must be between 1 and 65535")
		}
	}
	if c.RunScripts {
		if c.Refresh {
			return errors.New("--run-scripts can't be used with --refresh")
		}
		if c.ScriptDir == "" {
			return errors.New("--run-scripts requires --script-dir or PF_SCRIPT_DIR")
		}
	}
	return nil
}

// scriptEnv returns the tunnel and port forward details as environment
// variable assignments, for consumption by user scripts. prevPort is the
// forwarded port from the previous run (0 if none). PIA_PF_PORT_PREVIOUS is
// empty if there was no previous port, and PIA_PF_PORT_CHANGED is empty if the
// port did not change. PIA_JSON holds the tunnel as JSON, minus keys and
// secrets.
func scriptEnv(tun *pia.Tunnel, prevPort int) ([]string, error) {
	tunJSON, err := scriptJSON(tun)
	if err != nil {
		return nil, err
	}
	previous := ""
	if prevPort != 0 {
		previous = strconv.Itoa(prevPort)
	}
	changed := ""
	if tun.PFSig.Port != prevPort {
		changed = "1"
	}
	vars := []struct{ name, value string }{
		{"PIA_INTERFACE", tun.Interface},
		{"PIA_STATUS", tun.Status},
		{"PIA_MESSAGE", tun.Message},
		{"PIA_REGION_ID", tun.Region.Id},
		{"PIA_REGION_NAME", tun.Region.Name},
		// {"PIA_SERVER_PUBKEY", tun.ServerPubkey},
		{"PIA_SERVER_PORT", strconv.Itoa(tun.ServerPort)},
		{"PIA_SERVER_IP", tun.ServerIp},
		{"PIA_SERVER_VIP", tun.ServerVip},
		{"PIA_PEER_IP", tun.PeerIp},
		// {"PIA_PEER_PUBKEY", tun.PublicKey},
		{"PIA_DNS_SERVERS", strings.Join(tun.DnsServers, " ")},
		// {"PIA_TOKEN", tun.Token.Token},
		{"PIA_TOKEN_EXPIRY", tun.Token.Expiry.Format(time.RFC3339)},
		{"PIA_PF_PORT", strconv.Itoa(tun.PFSig.Port)},
		{"PIA_PF_PORT_PREVIOUS", previous},
		{"PIA_PF_PORT_CHANGED", changed},
		{"PIA_PF_EXPIRY", tun.PFSig.Expiry.Format(time.RFC3339)},
		// {"PIA_PF_SIGNATURE", tun.PFSig.Signature},
		// {"PIA_PF_PAYLOAD", tun.PFSig.Payload},
		{"PIA_JSON", tunJSON},
		// blank the credentials, which scripts would otherwise inherit
		{"PIA_USERNAME", ""},
		{"PIA_PASSWORD", ""},
	}
	env := make([]string, len(vars))
	for i, v := range vars {
		env[i] = v.name + "=" + v.value
	}
	return env, nil
}

// scriptJSON returns tun as JSON, with the fields that scriptEnv leaves out
// removed, as well as the private key.
func scriptJSON(tun *pia.Tunnel) (string, error) {
	b, err := json.Marshal(tun)
	if err != nil {
		return "", err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return "", err
	}
	delete(m, "server_key")
	delete(m, "peer_privkey")
	delete(m, "peer_pubkey")
	delete(m["token"].(map[string]any), "token")
	delete(m["PFSig"].(map[string]any), "signature")
	delete(m["PFSig"].(map[string]any), "payload")
	if dip, ok := m["DedicatedIP"].(map[string]any); ok {
		delete(dip, "key_hostname")
	}
	b, err = json.Marshal(m)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// listScripts returns the executable files in dir, sorted by name. Hidden
// files, directories, non-executable files, and files not owned by root or
// writable by group or others are skipped. dir itself must be owned by root
// and not writable by group or others, since otherwise anyone who can write to
// it could add a script.
func listScripts(dir string) ([]string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if info.Sys().(*syscall.Stat_t).Uid != 0 {
		return nil, errors.New("not owned by root")
	}
	if info.Mode().Perm()&0o022 != 0 {
		return nil, errors.New("writable by group or others")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var scripts []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		// stat rather than e.Info() so that symlinks are followed
		info, err := os.Stat(path)
		if err != nil {
			log.Printf("Skipping %s: %v", path, err)
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if info.Mode().Perm()&0o111 == 0 {
			log.Printf("Skipping %s: not executable", path)
			continue
		}
		if info.Sys().(*syscall.Stat_t).Uid != 0 {
			log.Printf("Skipping %s: not owned by root", path)
			continue
		}
		if info.Mode().Perm()&0o022 != 0 {
			log.Printf("Skipping %s: writable by group or others", path)
			continue
		}
		scripts = append(scripts, path)
	}
	return scripts, nil
}

// runScript executes the script at path, passing through our environment
// plus env, and connecting its output to ours.
func runScript(path string, env []string) error {
	cmd := exec.Command(path)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// runScripts runs the executables in dir with the tunnel details in their
// environment, returning a description of each failure. A script that fails
// does not stop the rest.
func runScripts(dir string, tun *pia.Tunnel, prevPort int) []string {
	scripts, err := listScripts(dir)
	if err != nil {
		log.Printf("Could not read script directory %s: %v", dir, err)
		return []string{"script directory " + dir}
	}
	env, err := scriptEnv(tun, prevPort)
	if err != nil {
		log.Printf("Could not prepare script environment: %v", err)
		return []string{"script environment"}
	}
	var failed []string
	for _, script := range scripts {
		if err := runScript(script, env); err != nil {
			log.Printf("Script %s failed: %v", script, err)
			failed = append(failed, "script "+script)
		}
	}
	return failed
}

// forwardPort ensures we have a valid token, requests a new port forward
// assignment unless refresh is set and there is a valid one to refresh, and
// binds it.
func forwardPort(tun *pia.Tunnel, username, password string, refresh bool) error {
	// ensure our token is still valid, if not grab a new one
	if !tun.Token.Valid() {
		if username == "" || password == "" {
			return errors.New("token expired and user/pass not provided")
		}
		token, err := pia.NewToken(username, password)
		if err != nil {
			return fmt.Errorf("could not refresh expired token: %w", err)
		}
		tun.Token = token
	}

	// request new port unless refresh, or if the assignment has expired or a
	// previous failure cleared it
	if !refresh || !tun.PFSig.Valid() {
		if err := tun.NewPFSig(); err != nil {
			return fmt.Errorf("could not get port forwarding signature: %w", err)
		}
	}

	// bind the port to our virtual IP. If already active, effectuates the refresh
	if err := tun.BindPF(); err != nil {
		return fmt.Errorf("could not bind port forwarding assignment: %w", err)
	}
	return nil
}

// updateCache forwards the port of the cached tunnel and saves the result,
// holding the cache lock throughout, so that pia-setup-tunnel can't replace
// the cache in the meantime. It returns the tunnel, the port forwarded on the
// previous run, and a description of each failure. Without a cached tunnel
// there is no port to forward and nothing to cache, and a tunnel with status
// ERROR and port 0 is returned.
func updateCache(cli *CLI) (tun *pia.Tunnel, prevPort int, failed []string) {
	noCache := func(err error) (*pia.Tunnel, int, []string) {
		return &pia.Tunnel{Interface: cli.IfName, Status: "ERROR", Message: err.Error()}, 0, []string{"cache"}
	}

	lock, err := pia.LockCache(cli.CacheDir, cli.IfName)
	if err != nil {
		log.Printf("Could not lock cache: %v", err)
		return noCache(err)
	}
	defer lock.Close()

	tun, err = pia.ReadCache(cli.CacheDir, cli.IfName)
	if err != nil {
		log.Printf("Could not read cache: %v", err)
		return noCache(err)
	}
	prevPort = tun.PFSig.Port

	// on failure, cache port 0, so that scripts see the port change to 0 and
	// then no further change while failures continue
	if err := forwardPort(tun, cli.Username, cli.Password, cli.Refresh); err != nil {
		log.Printf("Could not forward port: %v", err)
		failed = append(failed, "port forwarding")
		tun.PFSig = pia.PortForwardSig{}
		tun.Status = "ERROR"
		tun.Message = err.Error()
	}
	if err := tun.SaveCache(cli.CacheDir); err != nil {
		log.Printf("Could not save cache: %v", err)
		failed = append(failed, "cache")
	}
	return tun, prevPort, failed
}

// forceScripts runs the scripts with the port given on the command line, or
// the cached one, returning a description of each failure, with those from the
// scripts themselves in scriptsFailed. The port is reported as changed, with no
// previous port, so that scripts that act only on a change will apply it. The
// cache is only read, and is replaced atomically, so the cache lock isn't
// needed.
func forceScripts(cli *CLI) (failed, scriptsFailed []string) {
	tun, err := pia.ReadCache(cli.CacheDir, cli.IfName)
	if err != nil {
		log.Printf("Could not read cache: %v", err)
		return []string{"cache"}, nil
	}
	if cli.Port != nil {
		tun.PFSig.Port = *cli.Port
	}
	if tun.PFSig.Port == 0 {
		log.Print("There is no cached port; supply one with --port")
		return []string{"cached port"}, nil
	}
	fmt.Printf("Running scripts with port %d\n", tun.PFSig.Port)
	return nil, runScripts(cli.ScriptDir, tun, 0)
}

// exitIfFailed exits with status 1 if there were any failures, or 2 if it was
// only scripts that failed.
func exitIfFailed(failed, scriptsFailed []string) {
	all := slices.Concat(failed, scriptsFailed)
	if len(all) == 0 {
		return
	}
	log.Printf("Failed: %s", strings.Join(all, ", "))
	if len(failed) > 0 {
		os.Exit(1)
	}
	os.Exit(2)
}

func main() {
	var cli CLI
	kong.Parse(&cli, kong.Name("pia-portforward"))

	if cli.RunScripts {
		exitIfFailed(forceScripts(&cli))
		return
	}

	// the cache is saved and unlocked before running scripts, so that a
	// script that hangs can neither lose it nor block pia-setup-tunnel
	tun, prevPort, failed := updateCache(&cli)

	fmt.Printf("%s: %s (Port = %d)\n", tun.Status, tun.Message, tun.PFSig.Port)

	// run user scripts
	var scriptsFailed []string
	if cli.ScriptDir != "" {
		scriptsFailed = runScripts(cli.ScriptDir, tun, prevPort)
	}

	exitIfFailed(failed, scriptsFailed)
}
