package mqttclient

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/BAN1ce/skyTree/pkg/mqtt5"
	"github.com/BAN1ce/skyTree/pkg/mqtt5/wire"
)

func TestPublishDeadlineDoesNotExpireNextPing(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		name := "success"
		if blocked {
			name = "write_timeout"
		}
		t.Run(name, func(t *testing.T) {
			local, peer := net.Pipe()
			defer local.Close()
			defer peer.Close()
			c := &client{writeGate: make(chan struct{}, 1), conn: local, writer: wire.NewWriter(local, wire.EncodeOptions{})}
			// Bound the test even if the publish deadline is ignored.
			timer := time.AfterFunc(3*time.Second, func() { peer.Close() })
			defer timer.Stop()

			read := func() <-chan error {
				done := make(chan error, 1)
				go func() {
					_, err := wire.Decode(peer, wire.DecodeOptions{})
					done <- err
				}()
				return done
			}
			var published <-chan error
			if !blocked {
				published = read()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			_, err := c.Publish(ctx, PublishMessage{Topic: "test", QoS: 0})
			if blocked {
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatalf("blocked publish should time out, got %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if err := <-published; err != nil {
					t.Fatal(err)
				}
			}
			<-ctx.Done()
			ping := read()
			if err := c.writePacket(context.Background(), &mqtt5.Pingreq{}); err != nil {
				t.Fatalf("ping after publish deadline: %v", err)
			}
			if err := <-ping; err != nil {
				t.Fatal(err)
			}
		})
	}
}
