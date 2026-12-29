package cmd

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Meduzz/PocketGW/pkg/config"
	"github.com/Meduzz/PocketGW/pkg/models"
	"github.com/Meduzz/PocketGW/pkg/openai"
	"github.com/Meduzz/PocketGW/pkg/server"
	"github.com/Meduzz/helper/fp/result"
	"github.com/spf13/cobra"
)

func start(cmd *cobra.Command, _ []string) error {
	path, err := cmd.Flags().GetString("config")
	if err != nil {
		return err
	}

	cfg, err := config.Load(path)
	if err != nil {
		return err
	}

	modelClient := openai.New(nil)

	loadModelsResult := result.FlatBatch(cfg.Providers, func(p *config.Provider) ([]*models.Model, error) {
		ms, err := modelClient.ListModels(context.Background(), p)
		if err != nil {
			return nil, err
		}
		slog.Info("loaded models", "count", len(ms), "provider", p.Slug)
		return ms, nil
	})

	internalModels, err := loadModelsResult.Get()

	if err != nil {
		return err
	}

	srv := server.New(cfg, internalModels)

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errz := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", srv.Addr)
		errz <- srv.ListenAndServe()
	}()

	select {
	case err := <-errz:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		slog.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}
