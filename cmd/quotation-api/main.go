package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/cache"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/partner"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/platform"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/quotation"
	"github.com/GuilhermeOliveira591/mba_arquitetura_desafio_cotacao_seguros/internal/resilience"
)

func loadStartupConfig(env func(string) string) (platform.Config, error) {
	cfg, err := platform.LoadConfig(env)
	if err != nil {
		return platform.Config{}, fmt.Errorf("invalid configuration: %w", err)
	}
	return cfg, nil
}

func formatBootSeconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) + "s"
}

func main() {
	cfg, err := loadStartupConfig(platform.Environment())
	if err != nil {
		log.Fatal(err)
	}

	ctx, stopListening := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopListening()

	stopTelemetry, err := platform.StartTelemetry(context.Background(), cfg.Telemetry)
	if err != nil {
		log.Fatalf("telemetry: %v", err)
	}

	// Do not ping Redis at boot: the API must start and serve POST /quotes
	// even when Redis is stopped. Cache misses fail open to the partners.
	redisClient := redis.NewClient(&redis.Options{
		Addr:                  cfg.RedisAddr,
		MaxRetries:            -1,
		DialTimeout:           cfg.RedisTimeout,
		ReadTimeout:           cfg.RedisTimeout,
		WriteTimeout:          cfg.RedisTimeout,
		PoolTimeout:           cfg.RedisTimeout,
		ContextTimeoutEnabled: true,
	})
	defer func() {
		if err := redisClient.Close(); err != nil {
			log.Printf("quotation-api: redis close: %v", err)
		}
	}()

	log.Printf("quotation-api: partner_timeout=%s breaker_failure_threshold=%d breaker_open_duration=%s breaker_half_open_probes=%d cache_ttl_ceiling=%s redis_timeout=%s redis_addr=%s",
		cfg.PartnerTimeout, cfg.BreakerFailureThreshold, cfg.BreakerOpenDuration, cfg.BreakerHalfOpenProbes,
		formatBootSeconds(cfg.CacheTTLCeiling), cfg.RedisTimeout, cfg.RedisAddr)

	if err := resilience.ValidateCacheTTLCeiling(cfg.CacheTTLCeiling); err != nil {
		log.Fatalf("quotation-api: cache: %v", err)
	}

	partnerClient := partner.NewClient(partner.WithTimeout(cfg.PartnerTimeout))
	partnerNames := make([]string, 0, len(cfg.Partners))
	for _, p := range cfg.Partners {
		partnerNames = append(partnerNames, p.Name)
	}
	breakers := resilience.NewGroup(cfg.Partners, partnerClient, resilience.Config{
		FailureThreshold:         cfg.BreakerFailureThreshold,
		OpenTimeout:              cfg.BreakerOpenDuration,
		HalfOpenMaxProbes:        cfg.BreakerHalfOpenProbes,
		HalfOpenSuccessThreshold: 1,
		OnTransition: func(partner string, from, to resilience.State) {
			resilience.RecordBreakerTransition(partner, from, to)
		},
	})
	if err := resilience.BindBreakerState(breakers); err != nil {
		log.Fatalf("quotation-api: breaker metrics: %v", err)
	}
	resilience.InitSeries(partnerNames)
	quotation.InitResponseSeries()
	store := cache.NewRedis(redisClient, cfg.RedisTimeout)

	api := quotation.NewAPI(
		quotation.NewService(cfg.Partners, breakers, quotation.WithCache(func(q quotation.Quoter) quotation.Quoter {
			cached, err := resilience.NewCachedQuoter(q, store, cfg.CacheTTLCeiling)
			if err != nil {
				log.Fatalf("quotation-api: cache: %v", err)
			}
			return cached
		}), quotation.WithFallback()),
		cfg.Tenants,
	)

	server := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           platform.InstrumentHandler(api.Routes(), cfg.Telemetry.ServiceName),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		<-ctx.Done()
		log.Print("quotation-api: signal received, shutting down")
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			log.Printf("quotation-api: forced shutdown: %v", err)
		}
		if err := stopTelemetry(shutdown); err != nil {
			log.Printf("quotation-api: telemetry shutdown: %v", err)
		}
	}()

	log.Printf("quotation-api listening on %s | partners=%d brokers=%v",
		server.Addr, len(cfg.Partners), cfg.Tenants)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("server stopped: %v", err)
	}
}
