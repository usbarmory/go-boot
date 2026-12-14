// Copyright (c) The go-boot authors. All Rights Reserved.
//
// Use of this source code is governed by the license
// that can be found in the LICENSE file.

//go:build net

package cmd

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	_ "net/http/pprof"
	"os"
	"regexp"
	"strings"

	"github.com/gliderlabs/ssh"
	"github.com/usbarmory/go-net"

	"github.com/usbarmory/go-boot/shell"
	"github.com/usbarmory/go-boot/uefi"
	"github.com/usbarmory/go-boot/uefi/x64"

	// maintained set of TLS roots for any potential TLS client requests
	_ "golang.org/x/crypto/x509roots/fallback"
)

var (
	// Resolver represents the default name server
	Resolver = "8.8.8.8:53"

	iface  *gnet.Interface
	hwAddr net.HardwareAddr
)

const receiveMask = uefi.EFI_SIMPLE_NETWORK_RECEIVE_UNICAST |
	uefi.EFI_SIMPLE_NETWORK_RECEIVE_BROADCAST |
	uefi.EFI_SIMPLE_NETWORK_RECEIVE_PROMISCUOUS

func init() {
	shell.Add(shell.Cmd{
		Name:    "net",
		Args:    4,
		Pattern: regexp.MustCompile(`^net (\S+) (\S+) (\S+)( debug)?$`),
		Syntax:  "<ip> <mac> <gw> (debug)?",
		Help:    "start UEFI networking (static)",
		Fn:      netCmd,
	})

	shell.Add(shell.Cmd{
		Name:    "dhcp",
		Args:    2,
		Pattern: regexp.MustCompile(`^dhcp (\S+)( debug)?`),
		Syntax:  "<hostname> (debug)?",
		Help:    "start UEFI networking (dynamic)",
		Fn:      dhcpCmd,
	})

	shell.Add(shell.Cmd{
		Name:    "dns",
		Args:    1,
		Pattern: regexp.MustCompile(`^dns (.*)`),
		Syntax:  "<host>",
		Help:    "resolve domain",
		Fn:      dnsCmd,
	})

	net.SetDefaultNS([]string{Resolver})
}

func initNetwork(addr string, mac string, gateway string) (err error) {
	if iface != nil && net.SocketFunc != nil {
		return
	}

	nic, err := x64.UEFI.Boot.GetNetwork()

	if err != nil {
		return fmt.Errorf("could not locate network protocol, %v", err)
	}

	// clean up from previous initializations
	nic.Shutdown()
	nic.Stop()
	nic.Start()

	if err = nic.Initialize(); err != nil {
		return fmt.Errorf("could not initialize interface, %v", err)
	}

	if err = nic.ReceiveFilters(receiveMask, 0); err != nil {
		return fmt.Errorf("could not set receive filters, %v", err)
	}

	iface = &gnet.Interface{
		NetworkDevice: nic,
		Stack:         newStack(),
	}

	if err := iface.Init(addr, mac, gateway); err != nil {
		return fmt.Errorf("could not initialize networking, %v", err)
	}

	hwAddr, err = iface.Stack.HardwareAddress()

	if err != nil {
		return fmt.Errorf("could not get stack hw address: %v", err)
	}

	if err = nic.StationAddress(false, hwAddr); err != nil {
		return fmt.Errorf("could not set permanent station address, %v", err)
	}

	if err = iface.Stack.EnableICMP(); err != nil {
		return fmt.Errorf("could not enable ICMP, %v", err)
	}

	go iface.Start(context.Background())

	// hook interface into Go runtime
	net.SocketFunc = iface.Stack.Socket

	return
}

func startDebugServices(addr string) {
	ip, _, _ := strings.Cut(addr, `/`)

	log.Printf("starting debug servers:\n")
	log.Printf("\thttp://%s:80/debug/pprof\n", ip)
	log.Printf("\tssh://%s:22\n", ip)

	ssh.Handle(func(s ssh.Session) {
		c := &shell.Interface{
			Banner:     Banner,
			ReadWriter: s,
		}

		log.SetOutput(io.MultiWriter(os.Stdout, s))
		defer log.SetOutput(os.Stdout)

		c.Start(true)
	})

	go ssh.ListenAndServe(":22", nil)
	go http.ListenAndServe(":80", nil)
}

func netCmd(_ *shell.Interface, arg []string) (res string, err error) {
	if arg[1] == ":" {
		arg[1] = ""
	}

	if err = initNetwork(arg[0], arg[1], arg[2]); err != nil {
		return
	}

	if len(arg[3]) > 0 {
		startDebugServices(arg[0])
	}

	return fmt.Sprintf("network initialized (%s %s)\n", arg[0], hwAddr), nil
}

func dhcpCmd(_ *shell.Interface, arg []string) (res string, err error) {
	if err = initNetwork("", "", ""); err != nil {
		return
	}

	cfg := &gnet.DHCPConfig{
		Hostname: arg[0],
	}

	lease, err := iface.DHCP(context.Background(), cfg)

	if err != nil {
		return
	}

	if len(arg[1]) > 0 {
		startDebugServices(lease.Address.String())
	}

	return fmt.Sprintf("lease from %s gw:%s dns:%s duration:%s\nnetwork initialized (%s %s)\n",
		lease.Server,
		lease.Gateway,
		lease.DNS,
		lease.LeaseTime,
		lease.Address,
		hwAddr), nil
}

func dnsCmd(_ *shell.Interface, arg []string) (res string, err error) {
	cname, err := net.LookupHost(arg[0])

	if err != nil {
		return "", fmt.Errorf("query error: %v", err)
	}

	return fmt.Sprintf("%+v\n", cname), nil
}
