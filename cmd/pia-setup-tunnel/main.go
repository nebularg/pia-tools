package main

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/alecthomas/kong"
	"github.com/nebularg/pia-tools/internal/fileops"
	"github.com/nebularg/pia-tools/internal/pia"
)

type FileArgument map[string]string

type CLI struct {
	IfName    string   `short:"i" aliases:"ifname" default:"pia" help:"Name of interface IF; default output/template paths derive from IF under /etc/systemd/network."`
	Username  string   `short:"u" env:"PIA_USERNAME" required:"" help:"PIA username (required; may also be set via PIA_USERNAME)."`
	Password  string   `short:"p" env:"PIA_PASSWORD" required:"" help:"PIA password (required; may also be set via PIA_PASSWORD)."`
	Region    []string `short:"r" env:"PIA_REGION" default:"auto" help:"PIA region id (or 'auto'). Given several, separated by commas, the one with the lowest latency is used."`
	DIPToken  string   `short:"d" env:"DIP_TOKEN" help:"PIA dedicated IP token; connects to the dedicated IP instead of a region."`
	CacheDir  string   `short:"c" aliases:"cachedir" default:"/var/cache/pia" help:"Path in which to store security-sensitive cache files."`
	WGBinary  string   `short:"b" default:"wg" help:"Path to the 'wg' binary from wireguard-tools."`
	FromCache bool     `aliases:"cached" help:"Generate systemd-networkd files from the cached tunnel info."`

	// Comma-separated key/value spec parsed into a map by Kong.
	// Example:
	//   --netdev-file=output=/etc/systemd/network/pia.netdev,template=/etc/systemd/network/pia.netdev.tmpl,mode=0440,owner=fred,group=systemd-network
	NetdevFile  FileArgument `name:"netdev-file" mapsep:"," sep:"=" help:"File spec for generating the .netdev file (comma-separated key=value pairs). Keys: output,template,mode,owner,group"`
	NetworkFile FileArgument `name:"network-file" mapsep:"," sep:"=" help:"File spec for generating the .network file (comma-separated key=value pairs). Keys: output,template,mode,owner,group"`
}

func (c *CLI) AfterApply(ctx *kong.Context) error {
	_ = ctx
	const pathSN = "/etc/systemd/network"

	if c.DIPToken != "" && (len(c.DIPToken) != 32 || !strings.HasPrefix(c.DIPToken, "DIP")) {
		return errors.New("a dedicated IP token is 32 characters long and starts with \"DIP\"")
	}

	// Provide sane defaults if the flags are omitted or missing keys.
	if c.NetdevFile == nil {
		c.NetdevFile = map[string]string{}
	}
	if c.NetworkFile == nil {
		c.NetworkFile = map[string]string{}
	}

	if v := c.NetdevFile["output"]; v == "" {
		c.NetdevFile["output"] = fmt.Sprintf("%s/%s.netdev", pathSN, c.IfName)
	}
	if v := c.NetdevFile["template"]; v == "" {
		c.NetdevFile["template"] = fmt.Sprintf("%s/%s.netdev.tmpl", pathSN, c.IfName)
	}

	if v := c.NetworkFile["output"]; v == "" {
		c.NetworkFile["output"] = fmt.Sprintf("%s/%s.network", pathSN, c.IfName)
	}
	if v := c.NetworkFile["template"]; v == "" {
		c.NetworkFile["template"] = fmt.Sprintf("%s/%s.network.tmpl", pathSN, c.IfName)
	}

	return nil
}

// regionIDs cleans up the configured list of region ids, dropping blanks and
// duplicates. It returns nil if the region should be chosen automatically.
func regionIDs(configured []string) ([]string, error) {
	var ids []string
	for _, id := range configured {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if slices.Contains(ids, "auto") {
		if len(ids) > 1 {
			return nil, errors.New("region \"auto\" cannot be combined with other regions")
		}
		return nil, nil
	}
	return ids, nil
}

func writeFiles(netdev, network FileArgument, tun *pia.Tunnel) error {
	if fs, err := fileops.Parse(netdev); err != nil {
		return fmt.Errorf("Invalid --netdev-file: %w", err)
	} else if err := fs.Generate(tun); err != nil {
		return fmt.Errorf("Could not generate netdev file: %w", err)
	}
	if fs, err := fileops.Parse(network); err != nil {
		return fmt.Errorf("Invalid --network-file: %w", err)
	} else if err := fs.Generate(tun); err != nil {
		return fmt.Errorf("Could not generate network file: %w", err)
	}
	return nil
}

func main() {
	var cli CLI
	kong.Parse(&cli, kong.Name("pia-setup-tunnel"))

	if err := run(&cli); err != nil {
		log.Fatalf("%v", err)
	}
}

func run(cli *CLI) error {
	// If directed to use cached info, just read the cache and write the files
	if cli.FromCache {
		// grab the cached tunnel info
		tun, err := pia.ReadCache(cli.CacheDir, cli.IfName)
		if err != nil {
			return fmt.Errorf("Could not read cache: %w", err)
		}
		return writeFiles(cli.NetdevFile, cli.NetworkFile, tun)
	}

	ids, err := regionIDs(cli.Region)
	if err != nil && cli.DIPToken == "" {
		return err
	}

	token, err := pia.NewToken(cli.Username, cli.Password)
	if err != nil {
		return fmt.Errorf("Could not get token: %w", err)
	}

	// Use the dedicated IP if given, otherwise find the "best" reg_id if
	// requested
	var reg *pia.Region
	var dip *pia.DedicatedIP
	if cli.DIPToken != "" {
		dip, err = pia.FindDedicatedIP(token, cli.DIPToken)
		if err != nil {
			return err
		}
		reg = dip.Region()
		fmt.Printf("Using dedicated IP %s (%s), valid until %s\n", dip.Ip, dip.Cn, dip.Expiry.Format(time.DateTime))
		if !reg.PortForward {
			fmt.Println("Warning: this dedicated IP does not support port forwarding")
		}
	} else if len(ids) == 0 {
		regions, err := pia.RegionsWithLatency("")
		if err != nil {
			return fmt.Errorf("Could not enumerate regions: %w", err)
		}
		// region list should be sorted by latency from best to worst, so we
		// just need to find the first one in the list that has both port
		// forwarding and wireguard
		for i := range regions {
			r := &regions[i]
			if r.HasWg() && r.PortForward {
				reg = r
				fmt.Printf("Selected region %s (%s), having latency %d ms\n", r.Id, r.Name, r.Latency.Milliseconds())
				break
			}
		}
		if reg == nil {
			return errors.New("Could not find a region with port forwarding and WireGuard")
		}
	} else if len(ids) == 1 {
		reg, err = pia.FindRegion(ids[0])
		if err != nil {
			return err
		}
	} else {
		reg, err = pia.FindFastestRegion(ids)
		if err != nil {
			return err
		}
		fmt.Printf("Selected region %s (%s), having latency %d ms\n", reg.Id, reg.Name, reg.Latency.Milliseconds())
	}

	return setupTunnel(cli, reg, token, dip)
}

func setupTunnel(cli *CLI, reg *pia.Region, token pia.Token, dip *pia.DedicatedIP) error {
	// Create a Tunnel struct and populate it with fresh WG keys, the access
	// token, and the dedicated IP, if any
	tun := pia.NewTunnel(reg, cli.IfName)
	tun.Token = token
	tun.DedicatedIP = dip
	if err := genKeypair(tun, cli.WGBinary); err != nil {
		return fmt.Errorf("Could not generate keypair: %w", err)
	}

	// Register the WG keys to our account (identified by access token) or
	// dedicated IP
	if err := tun.Activate(); err != nil {
		return fmt.Errorf("Could not register public key: %w", err)
	}

	// Finally, populate the templates
	if err := writeFiles(cli.NetdevFile, cli.NetworkFile, tun); err != nil {
		return err
	}

	// Only replace the cached tunnel once setup has succeeded, so that a
	// failure doesn't wipe out a working configuration
	if err := saveCache(cli.CacheDir, tun); err != nil {
		return err
	}

	fmt.Println(tun.Status)
	return nil
}

// saveCache saves the tunnel to the cache, under the cache lock, so that it
// can't be overwritten by a pia-portforward run that read the previous one.
// Nothing here reads the cache, so the lock is needed only while saving.
func saveCache(cacheDir string, tun *pia.Tunnel) error {
	lock, err := pia.LockCache(cacheDir, tun.Interface)
	if err != nil {
		return fmt.Errorf("Could not lock cache: %w", err)
	}
	defer lock.Close()
	if err := tun.SaveCache(cacheDir); err != nil {
		return fmt.Errorf("Could not save cache: %w", err)
	}
	return nil
}
