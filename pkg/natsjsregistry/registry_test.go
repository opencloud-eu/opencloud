package natsjsregistry_test

import (
	"net"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/stretchr/testify/require"
	"go-micro.dev/v4/registry"

	"github.com/opencloud-eu/opencloud/pkg/natsjsregistry"
)

func startNats(t *testing.T, port int, storeDir string, jetStream bool) *server.Server {
	t.Helper()
	ns, err := server.NewServer(&server.Options{
		Host:      "127.0.0.1",
		Port:      port,
		NoLog:     true,
		NoSigs:    true,
		JetStream: jetStream,
		StoreDir:  storeDir,
	})
	require.NoError(t, err)
	go ns.Start()
	require.True(t, ns.ReadyForConnections(10*time.Second))
	return ns
}

// A NATS restart must not leave an extra registry connection behind.
func TestReconnectDoesNotLeakConnections(t *testing.T) {
	storeDir := t.TempDir()
	ns := startNats(t, server.RANDOM_PORT, storeDir, true)
	port := ns.Addr().(*net.TCPAddr).Port

	reg := natsjsregistry.NewRegistry(registry.Addrs(ns.ClientURL()))
	svc := &registry.Service{Name: "test", Version: "1", Nodes: []*registry.Node{{Id: "test-1", Address: "127.0.0.1:1"}}}
	require.NoError(t, reg.Register(svc))
	require.Equal(t, 1, ns.NumClients())

	// restart the server on the same port: the registry connection reconnects
	ns.Shutdown()
	ns.WaitForShutdown()
	ns = startNats(t, port, storeDir, true)
	t.Cleanup(ns.Shutdown)

	// the memory bucket is gone after the restart: the registry works again
	// once it has created it on a new connection
	require.Eventually(t, func() bool { return reg.Register(svc) == nil }, 20*time.Second, 100*time.Millisecond, "registry did not recover")
	svcs, err := reg.GetService("test")
	require.NoError(t, err)
	require.Len(t, svcs, 1)

	// the old connection is closed, only the new one is left
	require.Eventually(t, func() bool { return ns.NumClients() == 1 }, 5*time.Second, 50*time.Millisecond, "old connection was not closed")
	require.Never(t, func() bool { return ns.NumClients() != 1 }, 2*time.Second, 50*time.Millisecond)
}

// A check that fails for another reason than a missing bucket (here JetStream
// is not available after the restart) must not replace the connection or end
// the process.
func TestReconnectKeepsConnectionOnOtherErrors(t *testing.T) {
	storeDir := t.TempDir()
	ns := startNats(t, server.RANDOM_PORT, storeDir, true)
	port := ns.Addr().(*net.TCPAddr).Port

	reg := natsjsregistry.NewRegistry(registry.Addrs(ns.ClientURL()))
	svc := &registry.Service{Name: "test", Version: "1", Nodes: []*registry.Node{{Id: "test-1", Address: "127.0.0.1:1"}}}
	require.NoError(t, reg.Register(svc))

	ns.Shutdown()
	ns.WaitForShutdown()
	ns = startNats(t, port, storeDir, false)
	t.Cleanup(ns.Shutdown)

	// the registry reconnects and keeps that one connection while it retries
	require.Eventually(t, func() bool { return ns.NumClients() == 1 }, 20*time.Second, 50*time.Millisecond, "registry did not reconnect")
	require.Never(t, func() bool { return ns.NumClients() != 1 }, 3*time.Second, 50*time.Millisecond)
}
