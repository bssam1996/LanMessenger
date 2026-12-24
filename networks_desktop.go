//go:build !android

package main

import "net"

func localNetworks() []localNetwork {
	var networks []localNetwork
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, addr := range addrs {
			subnet, ok := addr.(*net.IPNet)
			if !ok || !privateIPv4(subnet.IP) {
				continue
			}
			ones, bits := subnet.Mask.Size()
			if bits != 32 || ones < 8 {
				continue
			}
			networks = append(networks, localNetwork{
				IP:     subnet.IP.To4(),
				Subnet: &net.IPNet{IP: subnet.IP.Mask(subnet.Mask).To4(), Mask: subnet.Mask},
			})
		}
	}
	return networks
}
