package testport

import (
	"context"
	"net"
	"strconv"
	"testing"
)

func TestReserveSkipsAPortTheProcessStillHolds(t *testing.T) {
	kernel := []int{41001, 41001, 41002}
	probe := func() (int, error) {
		port := kernel[0]
		kernel = kernel[1:]
		return port, nil
	}
	first, second := reserve(t, probe), reserve(t, probe)
	if first != 41001 || second != 41002 {
		t.Fatalf("reserved %d then %d, want 41001 then 41002: a port the kernel repeats must not be handed out twice", first, second)
	}
}

func TestReserveFreesAPortWhenItsTestEnds(t *testing.T) {
	probe := func() (int, error) { return 41003, nil }
	for _, name := range []string{"first holder", "next holder"} {
		t.Run(name, func(t *testing.T) {
			if got := reserve(t, probe); got != 41003 {
				t.Fatalf("reserved %d, want 41003", got)
			}
		})
	}
}

func TestReservedPortsLieBelowTheRangeTheKernelHandsOut(t *testing.T) {
	for name, take := range map[string]func(testing.TB) int{"TCP": TCP, "UDP": UDP, "TCP and UDP": TCPAndUDP} {
		t.Run(name, func(t *testing.T) {
			if port := take(t); port < lowestPort || port > highestPort {
				t.Fatalf("reserved %d, want one from %d to %d: a port from the kernel's own range can go to any socket that asks", port, lowestPort, highestPort)
			}
		})
	}
}

func TestAPortAnotherSocketHoldsIsNotBindable(t *testing.T) {
	port := TCPAndUDP(t)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

	tcp, err := listenConfig.Listen(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("listen on the reserved port: %v", err)
	}
	if bindable(port, true, false) || bindable(port, true, true) {
		t.Errorf("port %d counted as free while a listener holds its TCP side", port)
	}
	_ = tcp.Close()

	udp, err := listenConfig.ListenPacket(context.Background(), "udp", addr)
	if err != nil {
		t.Fatalf("bind the reserved port for UDP: %v", err)
	}
	defer udp.Close()
	if bindable(port, false, true) || bindable(port, true, true) {
		t.Errorf("port %d counted as free while a socket holds its UDP side", port)
	}
}
