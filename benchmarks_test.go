package safesocket

// =============================================================================
// ESSENTIAL PROCESS:
// End-to-end transport throughput, allocation, concurrency scaling, and round-trip
// tail-latency (p50/p95/p99) benchmark suite across TCP, mTLS (auto-hello),
// Reliable UDP, and Shared Memory (SHM) transports.
//
// DATA FLOW:
// 1. Input: Payload tiers (64B-1MB for stream/SHM; 64B-8KB for RUDP) and worker counts.
// 2. Logic: Executes complete client-server round trips and records latency histograms.
// 3. Output: Standard testing.B metrics (ns/op, B/op, allocs/op, MB/s, p50/p95/p99).
//
// KEY PARAMETERS:
// - b: Standard Go testing.B benchmark harness.
// =============================================================================

import (
	"bytes"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// -----------------------------------------------------------------------------

func reportPercentiles(b *testing.B, samples []int64) {
	b.Helper()
	if len(samples) == 0 {
		return
	}
	slices.Sort(samples)
	pct := func(p float64) float64 {
		idx := int(float64(len(samples)-1) * p)
		return float64(samples[idx])
	}
	b.ReportMetric(pct(0.50), "p50-ns/op")
	b.ReportMetric(pct(0.95), "p95-ns/op")
	b.ReportMetric(pct(0.99), "p99-ns/op")
}

// -----------------------------------------------------------------------------

func BenchmarkMatrix_TCP(b *testing.B) {
	sizes := []int{64, 512, 4 * 1024, 64 * 1024, 1024 * 1024}
	for _, size := range sizes {
		b.Run(fmt.Sprintf("size=%dB", size), func(b *testing.B) {
			srv, err := CreateServer("tcp-hello:bench-srv", "127.0.0.1:0", "", true)
			if err != nil {
				b.Fatalf("CreateServer failed: %v", err)
			}
			defer func() { _ = srv.Close() }()
			addr, _ := srv.GetAddr()

			go func() {
				conn, aErr := srv.Accept()
				if aErr != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				buf := make([]byte, size)
				for {
					n, rErr := conn.Read(buf)
					if rErr != nil {
						return
					}
					if _, wErr := conn.Write(buf[:n]); wErr != nil {
						return
					}
				}
			}()

			cli, err := CreateClient("tcp-hello:bench-cli", addr, "", true)
			if err != nil {
				b.Fatalf("CreateClient failed: %v", err)
			}
			defer func() { _ = cli.Close() }()

			payload := bytes.Repeat([]byte("T"), size)
			respBuf := make([]byte, size)
			samples := make([]int64, 0, b.N)

			b.ReportAllocs()
			b.SetBytes(int64(size))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				t0 := time.Now()
				if err := cli.Send(payload); err != nil {
					b.Fatalf("Send failed: %v", err)
				}
				if _, err := cli.Read(respBuf); err != nil {
					b.Fatalf("Read failed: %v", err)
				}
				samples = append(samples, time.Since(t0).Nanoseconds())
			}
			b.StopTimer()
			reportPercentiles(b, samples)
		})
	}
}

// -----------------------------------------------------------------------------

func BenchmarkMatrix_MTLS(b *testing.B) {
	dir := b.TempDir()
	// Generate ephemeral mTLS credentials in b.TempDir using helper shared by testing.TB
	caPath, srvCert, srvKey, cliCert, cliKey := writeBenchFleetCerts(b, dir)

	sizes := []int{64, 512, 4 * 1024, 64 * 1024}
	for _, size := range sizes {
		b.Run(fmt.Sprintf("size=%dB", size), func(b *testing.B) {
			srv, err := CreateServerWithConfig("auto-hello:config-server", "127.0.0.1:0", SocketConfig{
				CAFile:   caPath,
				CertFile: srvCert,
				KeyFile:  srvKey,
				TLSMode:  "strict",
			}, true)
			if err != nil {
				b.Fatalf("CreateServerWithConfig failed: %v", err)
			}
			defer func() { _ = srv.Close() }()
			addr, _ := srv.GetAddr()

			go func() {
				conn, aErr := srv.Accept()
				if aErr != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				buf := make([]byte, size)
				for {
					n, rErr := conn.Read(buf)
					if rErr != nil {
						return
					}
					if _, wErr := conn.Write(buf[:n]); wErr != nil {
						return
					}
				}
			}()

			cli, err := CreateClientWithConfig("tls-hello:notif-server", addr, SocketConfig{
				CAFile:     caPath,
				CertFile:   cliCert,
				KeyFile:    cliKey,
				ServerName: "127.0.0.1",
			}, true)
			if err != nil {
				b.Fatalf("CreateClientWithConfig failed: %v", err)
			}
			defer func() { _ = cli.Close() }()

			payload := bytes.Repeat([]byte("M"), size)
			respBuf := make([]byte, size)
			samples := make([]int64, 0, b.N)

			b.ReportAllocs()
			b.SetBytes(int64(size))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				t0 := time.Now()
				if err := cli.Send(payload); err != nil {
					b.Fatalf("Send failed: %v", err)
				}
				if _, err := cli.Read(respBuf); err != nil {
					b.Fatalf("Read failed: %v", err)
				}
				samples = append(samples, time.Since(t0).Nanoseconds())
			}
			b.StopTimer()
			reportPercentiles(b, samples)
		})
	}
}

// -----------------------------------------------------------------------------

func BenchmarkMatrix_SHM(b *testing.B) {
	sizes := []int{64, 512, 4 * 1024, 64 * 1024}
	for _, size := range sizes {
		b.Run(fmt.Sprintf("size=%dB", size), func(b *testing.B) {
			shmPath := filepath.Join(b.TempDir(), fmt.Sprintf("bench_%d.shm", size))
			srv, err := CreateServer("shm-hello:bench-shm-srv", shmPath, "", true)
			if err != nil {
				b.Fatalf("CreateServer shm failed: %v", err)
			}
			defer func() { _ = srv.Close() }()

			go func() {
				conn, aErr := srv.Accept()
				if aErr != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				buf := make([]byte, size)
				for {
					n, rErr := conn.Read(buf)
					if rErr != nil {
						return
					}
					if _, wErr := conn.Write(buf[:n]); wErr != nil {
						return
					}
				}
			}()

			cli, err := CreateClient("shm-hello:bench-shm-cli", shmPath, "", true)
			if err != nil {
				b.Fatalf("CreateClient shm failed: %v", err)
			}
			defer func() { _ = cli.Close() }()

			payload := bytes.Repeat([]byte("S"), size)
			respBuf := make([]byte, size)
			samples := make([]int64, 0, b.N)

			b.ReportAllocs()
			b.SetBytes(int64(size))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				t0 := time.Now()
				if err := cli.Send(payload); err != nil {
					b.Fatalf("SHM Send failed: %v", err)
				}
				if _, err := cli.Read(respBuf); err != nil {
					b.Fatalf("SHM Read failed: %v", err)
				}
				samples = append(samples, time.Since(t0).Nanoseconds())
			}
			b.StopTimer()
			reportPercentiles(b, samples)
		})
	}
}

// -----------------------------------------------------------------------------

func BenchmarkMatrix_RUDP(b *testing.B) {
	sizes := []int{64, 512, 1200, 8 * 1024}
	for _, size := range sizes {
		b.Run(fmt.Sprintf("size=%dB", size), func(b *testing.B) {
			cfg := SocketConfig{Reliable: true, Deadline: 3 * time.Second}
			srv, err := CreateServerWithConfig("udp:bench-rudp-srv", "127.0.0.1:0", cfg, true)
			if err != nil {
				b.Fatalf("CreateServerWithConfig rudp failed: %v", err)
			}
			defer func() { _ = srv.Close() }()
			addr, _ := srv.GetAddr()

			go func() {
				conn, aErr := srv.Accept()
				if aErr != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				buf := make([]byte, size+128)
				for {
					n, rErr := conn.Read(buf)
					if rErr != nil {
						return
					}
					if _, wErr := conn.Write(buf[:n]); wErr != nil {
						return
					}
				}
			}()

			cli, err := CreateClientWithConfig("udp:bench-rudp-cli", addr, cfg, true)
			if err != nil {
				b.Fatalf("CreateClientWithConfig rudp failed: %v", err)
			}
			defer func() { _ = cli.Close() }()

			payload := bytes.Repeat([]byte("U"), size)
			respBuf := make([]byte, size+128)
			samples := make([]int64, 0, b.N)

			b.ReportAllocs()
			b.SetBytes(int64(size))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				t0 := time.Now()
				if err := cli.Send(payload); err != nil {
					b.Fatalf("RUDP Send failed: %v", err)
				}
				if _, err := cli.Read(respBuf); err != nil {
					b.Fatalf("RUDP Read failed: %v", err)
				}
				samples = append(samples, time.Since(t0).Nanoseconds())
			}
			b.StopTimer()
			reportPercentiles(b, samples)
		})
	}
}

// -----------------------------------------------------------------------------

func BenchmarkMatrix_TCP_Concurrency(b *testing.B) {
	workerCounts := []int{1, 4, 16, 64}
	payload := bytes.Repeat([]byte("C"), 512)

	for _, workers := range workerCounts {
		b.Run(fmt.Sprintf("workers=%d", workers), func(b *testing.B) {
			srv, err := CreateServer("tcp:bench-conc-srv", "127.0.0.1:0", "", true)
			if err != nil {
				b.Fatalf("CreateServer failed: %v", err)
			}
			defer func() { _ = srv.Close() }()
			addr, _ := srv.GetAddr()

			go func() {
				for {
					conn, aErr := srv.Accept()
					if aErr != nil {
						return
					}
					go func() {
						defer func() { _ = conn.Close() }()
						buf := make([]byte, 1024)
						for {
							n, rErr := conn.Read(buf)
							if rErr != nil {
								return
							}
							if _, wErr := conn.Write(buf[:n]); wErr != nil {
								return
							}
						}
					}()
				}
			}()

			clients := make([]ClientSocket, workers)
			for i := 0; i < workers; i++ {
				cli, cErr := CreateClient("tcp:bench-conc-cli", addr, "", true)
				if cErr != nil {
					b.Fatalf("CreateClient[%d] failed: %v", i, cErr)
				}
				clients[i] = cli
			}
			defer func() {
				for _, c := range clients {
					_ = c.Close()
				}
			}()

			b.ReportAllocs()
			b.SetBytes(int64(len(payload)))
			b.ResetTimer()

			var wg sync.WaitGroup
			perWorker := b.N / workers
			if perWorker < 1 {
				perWorker = 1
			}
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(cli ClientSocket) {
					defer wg.Done()
					rbuf := make([]byte, 1024)
					for j := 0; j < perWorker; j++ {
						if err := cli.Send(payload); err != nil {
							return
						}
						if _, err := cli.Read(rbuf); err != nil {
							return
						}
					}
				}(clients[i])
			}
			wg.Wait()
			b.StopTimer()
		})
	}
}

// -----------------------------------------------------------------------------

func writeBenchFleetCerts(tb testing.TB, dir string) (string, string, string, string, string) {
	tb.Helper()
	return writeSelfSignedFleetCertsTB(tb, dir)
}
