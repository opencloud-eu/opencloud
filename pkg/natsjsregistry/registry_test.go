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

// restartNats stops ns and starts a new server on the same port
func restartNats(t *testing.T, ns *server.Server, storeDir string, jetStream bool) *server.Server {
	t.Helper()
	port := ns.Addr().(*net.TCPAddr).Port
	ns.Shutdown()
	ns.WaitForShutdown()
	ns = startNats(t, port, storeDir, jetStream)
	t.Cleanup(ns.Shutdown)
	return ns
}

// kick closes the registry connection on the server side, the server and its
// buckets stay as they are
func kick(t *testing.T, ns *server.Server) {
	t.Helper()
	connz, err := ns.Connz(nil)
	require.NoError(t, err)
	require.Len(t, connz.Conns, 1)
	require.NoError(t, ns.DisconnectClientByID(connz.Conns[0].Cid))
}

// totalConnections is the number of connections the server has accepted
func totalConnections(t *testing.T, ns *server.Server) uint64 {
	t.Helper()
	varz, err := ns.Varz(nil)
	require.NoError(t, err)
	return varz.TotalConnections
}

func newRegistry(t *testing.T, ns *server.Server) (registry.Registry, *registry.Service) {
	t.Helper()
	reg := natsjsregistry.NewRegistry(registry.Addrs(ns.ClientURL()))
	svc := &registry.Service{Name: "test", Version: "1", Nodes: []*registry.Node{{Id: "test-1", Address: "127.0.0.1:1"}}}
	require.NoError(t, reg.Register(svc))
	require.Equal(t, 1, ns.NumClients())
	return reg, svc
}

// NATS restarts must not leave extra registry connections behind.
func TestReconnectDoesNotLeakConnections(t *testing.T) {
	storeDir := t.TempDir()
	ns := startNats(t, server.RANDOM_PORT, storeDir, true)
	t.Cleanup(ns.Shutdown)
	reg, svc := newRegistry(t, ns)

	for i := range 3 {
		ns = restartNats(t, ns, storeDir, true)

		// the memory bucket is gone after the restart: the registry works again
		// once it has created it on a new connection
		require.Eventually(t, func() bool { return reg.Register(svc) == nil }, 20*time.Second, 100*time.Millisecond, "registry did not recover after restart %d", i+1)
		svcs, err := reg.GetService("test")
		require.NoError(t, err)
		require.Len(t, svcs, 1)

		// the old connection is closed, only the new one is left
		require.Eventually(t, func() bool { return ns.NumClients() == 1 }, 5*time.Second, 50*time.Millisecond, "old connection was not closed after restart %d", i+1)
	}
	require.Never(t, func() bool { return ns.NumClients() != 1 }, 2*time.Second, 50*time.Millisecond)
}

// When the bucket is still there after a reconnect, the connection is kept as
// it is.
func TestReconnectKeepsConnectionWhenBucketIsThere(t *testing.T) {
	ns := startNats(t, server.RANDOM_PORT, t.TempDir(), true)
	t.Cleanup(ns.Shutdown)
	reg, _ := newRegistry(t, ns)
	require.Equal(t, uint64(1), totalConnections(t, ns))

	kick(t, ns)

	// one reconnect and no replacement connection
	require.Eventually(t, func() bool { return ns.NumClients() == 1 && totalConnections(t, ns) == 2 }, 10*time.Second, 50*time.Millisecond, "registry did not reconnect")
	require.Never(t, func() bool { return totalConnections(t, ns) != 2 || ns.NumClients() != 1 }, 2*time.Second, 50*time.Millisecond)

	// the service registered before is still there
	svcs, err := reg.GetService("test")
	require.NoError(t, err)
	require.Len(t, svcs, 1)
}

// An empty bucket answers with ErrNoKeysFound. The store is replaced, which
// reuses the bucket, and only one connection is left.
func TestReconnectWithEmptyBucket(t *testing.T) {
	ns := startNats(t, server.RANDOM_PORT, t.TempDir(), true)
	t.Cleanup(ns.Shutdown)
	reg, svc := newRegistry(t, ns)
	require.NoError(t, reg.Deregister(svc))

	kick(t, ns)

	// one reconnect plus the replacement connection, the old one is closed
	require.Eventually(t, func() bool { return ns.NumClients() == 1 && totalConnections(t, ns) == 3 }, 10*time.Second, 50*time.Millisecond, "store was not replaced")
	require.Never(t, func() bool { return ns.NumClients() != 1 }, 2*time.Second, 50*time.Millisecond)
	require.NoError(t, reg.Register(svc))
}

// A check that fails for another reason than a missing bucket (here JetStream
// is not available after the restart) must not replace the connection or end
// the process.
func TestReconnectKeepsConnectionOnOtherErrors(t *testing.T) {
	storeDir := t.TempDir()
	ns := startNats(t, server.RANDOM_PORT, storeDir, true)
	t.Cleanup(ns.Shutdown)
	newRegistry(t, ns)

	ns = restartNats(t, ns, storeDir, false)

	// the registry reconnects and keeps that one connection while it retries
	require.Eventually(t, func() bool { return ns.NumClients() == 1 }, 20*time.Second, 50*time.Millisecond, "registry did not reconnect")
	require.Never(t, func() bool { return ns.NumClients() != 1 }, 3*time.Second, 50*time.Millisecond)
}
