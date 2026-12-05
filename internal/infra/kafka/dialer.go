package kafka

import (
	"context"
	"net"
	"strings"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

// LoopbackDialer also rewrites broker addresses received in Kafka metadata.
// This is necessary when a container connects to a broker exposed on its host.
func LoopbackDialer(host string, timeout time.Duration) kgo.Opt {
	dialer := &net.Dialer{Timeout: timeout}
	return kgo.Dialer(func(ctx context.Context, network, address string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, brokerAddress(address, host))
	})
}

func brokerAddress(address, host string) string {
	if host == "" {
		return address
	}
	original, port, err := net.SplitHostPort(address)
	if err != nil {
		return address
	}
	ip := net.ParseIP(original)
	if strings.EqualFold(original, "localhost") || (ip != nil && ip.IsLoopback()) {
		return net.JoinHostPort(host, port)
	}
	return address
}
