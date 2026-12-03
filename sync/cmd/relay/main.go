// Command relay runs the whiteboard relay server.
//
//	go run ./cmd/relay                          # in-memory store, :8080
//	go run ./cmd/relay -store=dynamo -table=whiteboard-ops
//
// Every flag can also be set by environment variable:
// ADDR, STORE, DYNAMO_TABLE.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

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
	addr := flag.String("addr", env("ADDR", ":8080"), "listen address")
	storeKind := flag.String("store", env("STORE", "memory"), "op store: memory or dynamo")
	table := flag.String("table", env("DYNAMO_TABLE", "whiteboard-ops"), "DynamoDB table name")
	flag.Parse()

	// JSON logs to stdout: CloudWatch Logs Insights can query the fields.
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := openStore(ctx, *storeKind, *table, log) 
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

	srv := &http.Server{Addr: *addr, Handler: r, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		log.Info("relay listening", "addr", *addr, "store", *storeKind)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("listen", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	log.Info("shutting down")
	hub.Shutdown() // WebSockets are hijacked, so srv.Shutdown won't close them
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv.Shutdown(sctx)
}

// builds the op log that will be used by relay.
// returns a ready to use store
func openStore(ctx context.Context, kind, table string, log *slog.Logger) (store.Store, error) {
	switch kind {
	case "memory":
		return store.NewMemory(), nil
	case "dynamo":
		cfg, err := config.LoadDefaultConfig(ctx)
		if err != nil {
			return nil, fmt.Errorf("aws config: %w", err)
		}
		d := store.NewDynamo(dynamodb.NewFromConfig(cfg), table)
		start := time.Now()
		// relay restart recovery step
		// scans the table and rebuilds the in-memory vv. otherwise, restarted relay would believe it holds nothing.
		if err := d.Load(ctx); err != nil {
			return nil, err
		}
		log.Info("store loaded", "table", table, "vv", d.VersionVector(),
			"duration_ms", time.Since(start).Milliseconds())
		return d, nil
	default:
		return nil, fmt.Errorf("unknown store %q (want memory or dynamo)", kind)
	}
}
