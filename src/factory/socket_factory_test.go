package factory

// =============================================================================
// ESSENTIAL PROCESS:
// Unit tests verifying factory configuration resolution, pure SocketConfig
// dynamism, TLSMode normalization, IsDocker overrides, and role-segregated facades.
//
// DATA FLOW:
// 1. Input: Environment variables, custom SocketConfig instances, and profile specs.
// 2. Logic: Asserts factory honors pure SocketConfig values and ignores stray env vars.
// 3. Output: Pass/fail unit test assertions.
//
// KEY PARAMETERS:
// - t: Testing handle.
// =============================================================================

import (
	"testing"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/facade"
	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/models"
)

// -----------------------------------------------------------------------------

func TestRegression_IgnoreEnvOverrides(t *testing.T) {
	t.Setenv("SAFE_SOCKET_HANDSHAKE_TIMEOUT_MS", "9999")
	t.Setenv("SAFE_SOCKET_IDLE_TIMEOUT_MS", "8888")
	t.Setenv("SAFE_SOCKET_HEARTBEAT_INTERVAL_MS", "7777")
	t.Setenv("DOCKER_ENV", "")

	sock, err := CreateWithConfig("tcp", "127.0.0.1:0", models.SocketConfig{}, "client", false)
	if err != nil {
		t.Fatalf("Failed to create socket: %v", err)
	}
	client, ok := sock.(*facade.SocketClient)
	if !ok {
		t.Fatalf("expected *facade.SocketClient, got %T", sock)
	}
	if client.Profile.GetConnectTimeout() != DefaultLocalHandshakeTimeout {
		t.Fatalf("expected local handshake timeout %dms (ignoring env), got %dms", DefaultLocalHandshakeTimeout, client.Profile.GetConnectTimeout())
	}
	if client.Config.Deadline != models.LocalTCPClientIdleTimeout {
		t.Fatalf("expected hybrid deadline %v (ignoring env), got %v", models.LocalTCPClientIdleTimeout, client.Config.Deadline)
	}
	if client.Config.HeartbeatInterval != models.LocalTCPClientHeartbeat {
		t.Fatalf("expected hybrid heartbeat %v (ignoring env), got %v", models.LocalTCPClientHeartbeat, client.Config.HeartbeatInterval)
	}
}

// -----------------------------------------------------------------------------

func TestFactory_PureConfigTLSModeAndIsDockerOverride(t *testing.T) {
	// 1. "local_plaintext" normalizes to "remote_only" (parity with microservice-toolbox)
	srvSock, err := CreateServerWithConfig("auto-hello:cfg-srv", "127.0.0.1:0", models.SocketConfig{
		TLSMode: "local_plaintext",
	}, false)
	if err != nil {
		t.Fatalf("expected local_plaintext TLSMode to be accepted, got %v", err)
	}
	srv := srvSock.(*facade.SocketServer)
	if srv.Config.TLSMode != "remote_only" {
		t.Fatalf("expected local_plaintext normalized to remote_only, got %q", srv.Config.TLSMode)
	}

	// 2. Explicit SocketConfig.IsDocker overrides environment cleanly without reading CONTAINER/DOCKER_ENV
	t.Setenv("DOCKER_ENV", "")
	isDocker := true
	cliSock, err := CreateClientWithConfig("tcp-hello:docker-cli", "127.0.0.1:9020", models.SocketConfig{
		IsDocker: &isDocker,
	}, false)
	if err != nil {
		t.Fatalf("CreateClientWithConfig(IsDocker=true) failed: %v", err)
	}
	cli := cliSock.(*facade.SocketClient)
	if cli.Config.Deadline != models.DockerTCPClientIdleTimeout || cli.Config.HeartbeatInterval != models.DockerTCPClientHeartbeat {
		t.Fatalf("expected Docker hybrid timeouts (%v, %v), got (%v, %v)",
			models.DockerTCPClientIdleTimeout, models.DockerTCPClientHeartbeat,
			cli.Config.Deadline, cli.Config.HeartbeatInterval)
	}

	// 3. RequireVerifiedIdentity on raw "tls" (ProtocolNone) fails fast on cold path
	if _, err := CreateServerWithConfig("tls:raw-tls", "127.0.0.1:0", models.SocketConfig{
		RequireVerifiedIdentity: true,
	}, false); err == nil {
		t.Fatal("expected RequireVerifiedIdentity on raw tls (ProtocolNone) to fail fast")
	}

	// 4. Case-insensitive socketType ("Client", "Server") accepted
	if _, err := Create("tcp", "127.0.0.1:0", "", "Client", false); err != nil {
		t.Fatalf("expected mixed-case 'Client' socketType to succeed, got %v", err)
	}
	if _, err := Create("tcp", "127.0.0.1:0", "", "Server", false); err != nil {
		t.Fatalf("expected mixed-case 'Server' socketType to succeed, got %v", err)
	}

	// 5. ResolveRuntimeConfig computes dynamic KeepAlivePeriod (15s Docker, 30s local, 0 SHM/UDP)
	localRes := models.ResolveRuntimeConfig(string(interfaces.TransportFramedTCP), "client", 200, true, false, models.SocketConfig{})
	if localRes.KeepAlivePeriod != models.LocalTCPKeepAlivePeriod {
		t.Fatalf("expected local KeepAlive %v, got %v", models.LocalTCPKeepAlivePeriod, localRes.KeepAlivePeriod)
	}
	dockerRes := models.ResolveRuntimeConfig(string(interfaces.TransportFramedTCP), "client", 200, false, true, models.SocketConfig{})
	if dockerRes.KeepAlivePeriod != models.DockerTCPKeepAlivePeriod {
		t.Fatalf("expected Docker KeepAlive %v, got %v", models.DockerTCPKeepAlivePeriod, dockerRes.KeepAlivePeriod)
	}
	shmRes := models.ResolveRuntimeConfig(string(interfaces.TransportShm), "client", 100, true, false, models.SocketConfig{})
	if shmRes.KeepAlivePeriod != 0 || !shmRes.DisableTimeout || shmRes.IdleTimeout != 0 {
		t.Fatalf("expected SharedMemory infinite wait and 0 KeepAlive, got %+v", shmRes)
	}
	if localRes.IdleTimeout != models.LocalTCPClientIdleTimeout || dockerRes.IdleTimeout != models.DockerTCPClientIdleTimeout {
		t.Fatalf("unexpected resolved idle timeouts: local=%v docker=%v", localRes.IdleTimeout, dockerRes.IdleTimeout)
	}
	_ = time.Second
}

// -----------------------------------------------------------------------------

func TestAutoHelloProfile_LocalVsRemote(t *testing.T) {
	// 1. Local destination -> Should resolve to TCP transport
	localSocket, err := Create("auto-hello:test-local", "127.0.0.2:9020", "", "client", false)
	if err != nil {
		t.Fatalf("Failed to create auto-hello socket for local address: %v", err)
	}
	if localSocket == nil {
		t.Fatal("Expected localSocket to be non-nil")
	}

	// 2. Remote destination -> Should resolve to TLS transport
	remoteSocket, err := Create("auto-hello:test-remote", "203.0.113.50:9020", "", "client", false)
	if err != nil {
		t.Fatalf("Failed to create auto-hello socket for remote address: %v", err)
	}
	if remoteSocket == nil {
		t.Fatal("Expected remoteSocket to be non-nil")
	}
}

// -----------------------------------------------------------------------------

func TestUnifiedHybridTimeoutAndInfiniteWait(t *testing.T) {
	// 1. SHM via Create() and CreateHybrid() must preserve Deadline=0 & DisableTimeout=true
	shmSock, err := Create("shm-hello:svc-shm", "/tmp/test_shm_timeout", "", "client", false)
	if err != nil {
		t.Fatalf("Create(shm-hello) failed: %v", err)
	}
	shmClient := shmSock.(*facade.SocketClient)
	if !shmClient.Config.DisableTimeout || shmClient.Config.Deadline != 0 {
		t.Fatalf("Expected SHM Create to preserve infinite wait (DisableTimeout=true, Deadline=0), got %+v", shmClient.Config)
	}

	shmHybridCfg := models.NewHybridSocketConfig("shm-hello", "client", "", false)
	shmHybridSock, err := CreateWithConfig("shm-hello:svc-shm", "/tmp/test_shm_hybrid", shmHybridCfg, "client", false)
	if err != nil {
		t.Fatalf("CreateWithConfig(shm-hello) failed: %v", err)
	}
	shmHybridClient := shmHybridSock.(*facade.SocketClient)
	if !shmHybridClient.Config.DisableTimeout || shmHybridClient.Config.Deadline != 0 {
		t.Fatalf("Expected SHM Hybrid to preserve infinite wait, got %+v", shmHybridClient.Config)
	}

	// 2. Explicit DisableTimeout: true and Deadline: -1 must result in Deadline=0 (infinite)
	infSock1, err := CreateWithConfig("tcp", "127.0.0.1:0", models.SocketConfig{DisableTimeout: true}, "client", false)
	if err != nil {
		t.Fatalf("CreateWithConfig(DisableTimeout: true) failed: %v", err)
	}
	c1 := infSock1.(*facade.SocketClient)
	if !c1.Config.DisableTimeout || c1.Config.Deadline != 0 || c1.Config.HeartbeatInterval != -1 {
		t.Fatalf("Expected infinite config, got %+v", c1.Config)
	}

	infSock2, err := CreateWithConfig("tcp", "127.0.0.1:0", models.SocketConfig{Deadline: -1}, "server", false)
	if err != nil {
		t.Fatalf("CreateWithConfig(Deadline: -1) failed: %v", err)
	}
	s2 := infSock2.(*facade.SocketServer)
	if !s2.Config.DisableTimeout || s2.Config.Deadline != 0 || s2.Config.HeartbeatInterval != -1 {
		t.Fatalf("Expected infinite server config, got %+v", s2.Config)
	}

	// 3. Standard Create("tcp") uses ResolveHybridTimeouts (60s/24s local client, 10m/0s local server)
	expectedCliD, expectedCliHB := models.ResolveHybridTimeouts("tcp", "client", models.IsDockerRuntime())
	tcpCliSock, err := Create("tcp", "127.0.0.1:0", "", "client", false)
	if err != nil {
		t.Fatalf("Create(tcp client) failed: %v", err)
	}
	tcpCli := tcpCliSock.(*facade.SocketClient)
	if tcpCli.Config.Deadline != expectedCliD || tcpCli.Config.HeartbeatInterval != expectedCliHB {
		t.Fatalf("Expected hybrid TCP client (%v, %v), got (%v, %v)", expectedCliD, expectedCliHB, tcpCli.Config.Deadline, tcpCli.Config.HeartbeatInterval)
	}

	expectedSrvD, expectedSrvHB := models.ResolveHybridTimeouts("tcp", "server", models.IsDockerRuntime())
	tcpSrvSock, err := Create("tcp", "127.0.0.1:0", "", "server", false)
	if err != nil {
		t.Fatalf("Create(tcp server) failed: %v", err)
	}
	tcpSrv := tcpSrvSock.(*facade.SocketServer)
	if tcpSrv.Config.Deadline != expectedSrvD || tcpSrv.Config.HeartbeatInterval != expectedSrvHB {
		t.Fatalf("Expected hybrid TCP server (%v, %v), got (%v, %v)", expectedSrvD, expectedSrvHB, tcpSrv.Config.Deadline, tcpSrv.Config.HeartbeatInterval)
	}
}

// -----------------------------------------------------------------------------

func TestRoleSegregatedClientAndServer(t *testing.T) {
	srv, err := CreateServer("tcp-hello:role-srv", "127.0.0.1:0", "127.0.0.1", true)
	if err != nil {
		t.Fatalf("CreateServer failed: %v", err)
	}
	defer func() { _ = srv.Close() }()

	var _ interfaces.ServerSocket = srv
	addr, err := srv.GetAddr()
	if err != nil {
		t.Fatalf("GetAddr failed: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		conn, err := srv.Accept()
		if err != nil {
			errCh <- err
			return
		}
		defer func() { _ = conn.Close() }()
		msg, err := conn.ReadMessage()
		if err != nil {
			errCh <- err
			return
		}
		_, err = conn.Write(msg)
		errCh <- err
	}()

	cli, err := CreateClient("tcp-hello:role-cli", addr, "127.0.0.1", true)
	if err != nil {
		t.Fatalf("CreateClient failed: %v", err)
	}
	defer func() { _ = cli.Close() }()

	var _ interfaces.ClientSocket = cli
	if err := cli.Send([]byte("ROLE_SEGREGATED_OK")); err != nil {
		t.Fatalf("Client Send failed: %v", err)
	}
	resp, err := cli.ReadMessage()
	if err != nil {
		t.Fatalf("Client ReadMessage failed: %v", err)
	}
	if string(resp) != "ROLE_SEGREGATED_OK" {
		t.Fatalf("Unexpected response: %q", string(resp))
	}
	if err := <-errCh; err != nil {
		t.Fatalf("Server error: %v", err)
	}
}
