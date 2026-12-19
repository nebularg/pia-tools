package pia

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type Region struct {
	Id          string              `json:"id"`
	Name        string              `json:"name"`
	PortForward bool                `json:"port_forward"`
	Geo         bool                `json:"geo"`
	Servers     map[string][]Server `json:"servers"`
	Latency     time.Duration
}

func (self *Region) server(typ string) *Server {
	s, ok := self.Servers[typ]
	if !ok {
		return nil
	}
	return &s[0]
}

func (self *Region) WgServer() *Server {
	return self.server("wg")
}

func (self *Region) MetaServer() *Server {
	return self.server("meta")
}

func (self *Region) HasWg() bool {
	return self.WgServer() != nil
}

// setLatency sets Latency to the time taken to open a TCP connection to the
// region's meta server, as PIA's manual-connections scripts measure it, or to 0
// if the server could not be reached within a second.
func (self *Region) setLatency() {
	self.Latency = time.Duration(0)
	meta := self.MetaServer()
	if meta == nil {
		return
	}
	start := time.Now()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(meta.Ip, "443"), 1*time.Second)
	if err != nil {
		return
	}
	self.Latency = time.Since(start)
	conn.Close()
}

func RegionsWithLatency() ([]Region, error) {
	regions, err := Regions()
	if err != nil {
		return nil, err
	}
	sortByLatency(regions)
	return regions, nil
}

// sortByLatency measures the latency of each region and sorts them from best to
// worst, with any unreachable regions last.
func sortByLatency(regions []Region) {
	// parallelize the connections, obviously, or we'll be here all day
	var done sync.WaitGroup
	for i := range regions {
		r := &regions[i]
		done.Add(1)
		go func(done *sync.WaitGroup) {
			r.setLatency()
			done.Done()
		}(&done)
	}
	done.Wait()

	// sort by increasing latency
	sort.Slice(regions, func(i, j int) bool {
		if regions[i].Latency == 0 {
			return false
		}
		if regions[j].Latency == 0 {
			return true
		}
		return regions[i].Latency < regions[j].Latency
	})
}

func Regions() ([]Region, error) {
	const pia_url_servers = "https://serverlist.piaservers.net/vpninfo/servers/v6"
	resp, err := httpClient.Get(pia_url_servers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("could not get server list: %s", resp.Status)
	}

	// the JSON is followed by a newline and a signature, which Decode leaves
	// unread
	var _r struct {
		Regions []Region `json:"regions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&_r); err != nil {
		return nil, err
	}
	return _r.Regions, nil
}

func FindRegion(id string) (*Region, error) {
	regions, err := Regions()
	if err != nil {
		return nil, err
	}
	for i := range regions {
		r := &regions[i]
		if r.Id == id {
			if r.WgServer() == nil {
				return nil, fmt.Errorf("Region %s (%s) was found but does not have a WireGuard server", r.Id, r.Name)
			}
			r.setLatency()
			if r.Latency == 0 {
				fmt.Fprintf(os.Stderr, "Warning: region %s (%s) is not currently reachable\n", r.Id, r.Name)
			}
			return r, nil
		}
	}
	return nil, fmt.Errorf("Could not find region %s", id)
}

// FindFastestRegion returns the region with the lowest latency among those with
// the given ids.
func FindFastestRegion(ids []string) (*Region, error) {
	regions, err := Regions()
	if err != nil {
		return nil, err
	}
	candidates, err := candidateRegions(regions, ids)
	if err != nil {
		return nil, err
	}
	sortByLatency(candidates)
	r := &candidates[0]
	if r.Latency == 0 {
		fmt.Fprintf(os.Stderr, "Warning: no usable region is currently reachable; trying %s (%s)\n", r.Id, r.Name)
	}
	return r, nil
}

// candidateRegions returns the regions with the given ids, in that order,
// leaving out any that are unknown or have no WireGuard server. Regions without
// port forwarding are also left out, unless none of them support it.
func candidateRegions(regions []Region, ids []string) ([]Region, error) {
	byId := make(map[string]*Region, len(regions))
	for i := range regions {
		byId[regions[i].Id] = &regions[i]
	}

	var withPF, withoutPF []Region
	for _, id := range ids {
		r, ok := byId[id]
		switch {
		case !ok:
			fmt.Fprintf(os.Stderr, "Warning: skipping region %s: not found\n", id)
		case !r.HasWg():
			fmt.Fprintf(os.Stderr, "Warning: skipping region %s (%s): no WireGuard server\n", r.Id, r.Name)
		case r.PortForward:
			withPF = append(withPF, *r)
		default:
			withoutPF = append(withoutPF, *r)
		}
	}

	if len(withPF) == 0 {
		if len(withoutPF) == 0 {
			return nil, fmt.Errorf("None of the regions %s are usable", strings.Join(ids, ", "))
		}
		return withoutPF, nil
	}
	for _, r := range withoutPF {
		fmt.Fprintf(os.Stderr, "Skipping region %s (%s): no port forwarding\n", r.Id, r.Name)
	}
	return withPF, nil
}
