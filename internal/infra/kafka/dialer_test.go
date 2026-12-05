package kafka

import "testing"

const (
	testLocalBroker  = "127.0.0.1:29092"
	testDockerHost   = "host.docker.internal"
	testDockerBroker = "host.docker.internal:9092"
)

func TestBrokerAddress(t *testing.T) {
	for _, tc := range []struct{ name, address, host, want string }{
		{"local_run", testLocalBroker, "", testLocalBroker},
		{"metadata_ipv4", testLocalBroker, testDockerHost, "host.docker.internal:29092"},
		{"metadata_ipv6", "[::1]:9092", testDockerHost, testDockerBroker},
		{"bootstrap", "localhost:9092", testDockerHost, testDockerBroker},
		{"other_loopback", "127.0.0.2:9092", testDockerHost, testDockerBroker},
		{"remote_broker", "broker.example:9092", testDockerHost, "broker.example:9092"},
		{"private_ip", "10.0.0.1:9092", testDockerHost, "10.0.0.1:9092"},
		{"invalid", "bad", testDockerHost, "bad"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := brokerAddress(tc.address, tc.host); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}
