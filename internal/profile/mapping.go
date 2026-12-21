package profile

import (
	"net"
	"slices"
	"strconv"
	"strings"
)

const (
	Local  = "local"
	Remote = "remote"
	SOCKS  = "socks5"
)

// Mapping belongs to a saved profile. Runtime state never enters a snapshot.
type Mapping struct {
	ID, ProfileID, Name, Kind string
	ListenIP, Host            string
	Port, TargetPort          int
	OnConnect, OnLaunch       bool
	// Bind consent to the actual address, including across configuration edits.
	ApprovedIP string
}

func (r Mapping) Listen() string { return net.JoinHostPort(r.ListenIP, strconv.Itoa(r.Port)) }
func (r Mapping) Target() string { return net.JoinHostPort(r.Host, strconv.Itoa(r.TargetPort)) }
func (r Mapping) Valid() bool {
	ip := net.ParseIP(r.ListenIP)
	if r.ID == "" || r.ProfileID == "" || strings.TrimSpace(r.Name) == "" || ip == nil || (!ip.IsLoopback() && r.ApprovedIP != r.ListenIP) || r.Port < 1 || r.Port > 65535 {
		return false
	}
	switch r.Kind {
	case Local, Remote:
		return (Profile{Host: r.Host, Port: r.TargetPort}).validAddress()
	case SOCKS:
		return r.Host == "" && r.TargetPort == 0
	}
	return false
}

func (d Data) WithMapping(r Mapping, remove bool) Data {
	d.Mappings = slices.DeleteFunc(slices.Clone(d.Mappings), func(v Mapping) bool { return v.ID == r.ID })
	if !remove {
		d.Mappings = append(d.Mappings, r)
	}
	return d
}
