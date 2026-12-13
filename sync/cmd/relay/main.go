// Command relay runs the whiteboard relay server.
//
//	go run ./cmd/relay                                  # in-memory store, :8080
//	go run ./cmd/relay -addr :18082                     # listen on another port
//	STORE=dynamo DYNAMO_TABLE=whiteboard-ops go run ./cmd/relay
//
// Settings come from environment variables: ADDR, STORE, DYNAMO_TABLE.
// The -addr flag overrides ADDR.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/gin-gonic/gin"

	"github.com/aidandomondon/cs6650-final-project/sync/relay"
	"github.com/aidandomondon/cs6650-final-project/sync/store"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	addrFlag := flag.String("addr", env("ADDR", ":8080"), "listen address, e.g. :18082 (overrides ADDR)")
	flag.Parse()
	addr := *addrFlag
	storeKind := env("STORE", "memory")
	table := env("DYNAMO_TABLE", "whiteboard-ops")

	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	st, err := openStore(context.Background(), storeKind, table, log)
	if err != nil {
		log.Error("open store", "err", err)
		os.Exit(1)
	}
	hub := relay.New(st, log, relay.DefaultOptions())

	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())
	r.GET("/healthz", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	r.GET("/stats", func(c *gin.Context) { c.JSON(http.StatusOK, hub.Stats()) })
	r.GET("/ws", func(c *gin.Context) { hub.ServeWS(c.Writer, c.Request) })

	log.Info("relay listening", "addr", addr, "store", storeKind)
	if err := r.Run(addr); err != nil {
		log.Error("listen", "err", err)
		os.Exit(1)
	}
}

// builds the op log that will be used by relay.
// returns a ready to use store
func openStore(ctx context.Context, kind, table string, log *slog.Logger) (*store.OpLog, error) {
	switch kind {
	case "memory":
		return store.NewMemory(), nil
	case "dynamo":
		cfg, err := config.LoadDefaultConfig(ctx,
			// A DynamoDB call stuck on a dead connection fails after 3s instead
			// of hanging.
			config.WithHTTPClient(awshttp.NewBuildableClient().WithTimeout(3*time.Second)),
			config.WithRetryMaxAttempts(5), // default is 3
		)
		if err != nil {
			return nil, fmt.Errorf("aws config: %w", err)
		}
		start := time.Now()
		// relay restart recovery step
		// scans the table and rebuilds the in-memory vv. otherwise, restarted relay would believe it holds nothing.
		l, err := store.NewDynamo(ctx, dynamodb.NewFromConfig(cfg), table)
		if err != nil {
			return nil, err
		}
		log.Info("store loaded", "table", table, "vv", l.VersionVector(),
			"duration_ms", time.Since(start).Milliseconds())
		return l, nil
	default:
		return nil, fmt.Errorf("unknown store %q (want memory or dynamo)", kind)
	}
}
