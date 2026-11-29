package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/heathcliff26/promremote/v2/promremote"
	"github.com/heathcliff26/simple-fileserver/pkg/middleware"
	"github.com/heathcliff26/speedtest-exporter/pkg/cache"
	"github.com/heathcliff26/speedtest-exporter/pkg/collector"
	"github.com/heathcliff26/speedtest-exporter/pkg/config"
	"github.com/heathcliff26/speedtest-exporter/pkg/speedtest"
	"github.com/heathcliff26/speedtest-exporter/pkg/version"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	configPath  string
	env         bool
	showVersion bool
)

// Initialize the logger
func init() {
	flag.StringVar(&configPath, "config", "", "Optional: Path to config file")
	flag.BoolVar(&env, "env", false, "Used together with -config, when set will expand enviroment variables in config")
	flag.BoolVar(&showVersion, "version", false, "Show the version information and exit")
}

// Handle requests to the webroot.
// Serves static, human-readable HTML that provides a link to /metrics
func ServerRootHandler(w http.ResponseWriter, r *http.Request) {
	fmt.Fprint(w, "<html><body><h1>Welcome to speedtest-exporter</h1>Click <a href='/metrics'>here</a> to see metrics.</body></html>")
}

func createSpeedtest(path string, serverID int) (speedtest.Speedtest, error) {
	if path == "" {
		slog.Debug("Using go-native speedtest implementation")
		return speedtest.NewSpeedtest(serverID), nil
	} else {
		slog.Debug("Using external speedtest-cli binary", "path", path)
		return speedtest.NewSpeedtestCLI(path)
	}
}

func createServer(port int, reg *prometheus.Registry) *http.Server {
	router := http.NewServeMux()
	router.HandleFunc("/", ServerRootHandler)
	router.Handle("/metrics", middleware.Logging(promhttp.HandlerFor(reg, promhttp.HandlerOpts{Registry: reg})))

	return &http.Server{
		Addr:        ":" + strconv.Itoa(port),
		Handler:     router,
		ReadTimeout: 10 * time.Second,
		// The speedtest takes roughly 22-24 seconds on average.
		// Ensure timeout has some buffer for a worst case.
		WriteTimeout: 60 * time.Second,
	}
}

// Fetch the available Ookla speedtest servers and print them to w as a table.
func runListServers(w io.Writer) error {
	servers, err := speedtest.ListServers()
	if err != nil {
		return err
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSPONSOR\tCITY\tHOST\tCOUNTRY\tDISTANCE (km)\tLATENCY")
	for _, s := range servers {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%.1f\t%s\n", s.ID, s.Sponsor, s.Name, s.Host, s.Country, s.Distance, s.Latency)
	}
	return tw.Flush()
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "list-servers" {
		if err := runListServers(os.Stdout); err != nil {
			slog.Error("Failed to fetch server list", "err", err)
			os.Exit(1)
		}
		return
	}

	flag.Parse()

	if showVersion {
		fmt.Print(version.Version())
		os.Exit(0)
	}

	cfg, err := config.LoadConfig(configPath, env)
	if err != nil {
		slog.Error("Could not load configuration", slog.String("path", configPath), slog.String("err", err.Error()))
		os.Exit(1)
	}

	s, err := createSpeedtest(cfg.SpeedtestCLI, cfg.ServerID)
	if err != nil {
		slog.Error("Failed initialize speedtest", "err", err)
		os.Exit(1)
	}

	var storage cache.Storage
	switch cfg.CacheType {
	case cache.TypeMemory:
		storage = nil
	case cache.TypeFile:
		storage = cache.NewFileStorage("/cache/speedtest-result.json")
	case cache.TypeKubernetes:
		storage = cache.NewK8sStorage()
	default:
		slog.Error("Unknown cache type", slog.String("type", cfg.CacheType))
	}
	resultCache := cache.NewCache(storage, cfg.Cache)

	collector, err := collector.NewCollector(resultCache, s, cfg.Instance)
	if err != nil {
		slog.Error("Failed to create collector", "err", err)
		os.Exit(1)
	}

	reg := prometheus.NewRegistry()
	reg.MustRegister(collector)

	if cfg.Remote.Enable {
		opts := []promremote.ClientOption{promremote.WithInstanceLabel(cfg.Remote.Instance), promremote.WithJobLabel(cfg.Remote.JobName)}
		if cfg.Remote.Username != "" {
			opts = append(opts, promremote.WithBasicAuth(cfg.Remote.Username, cfg.Remote.Password))
		}
		rwClient, err := promremote.NewWriteClient(cfg.Remote.URL, reg, opts...)
		if err != nil {
			slog.Error("Failed to create remote write client", "err", err)
			os.Exit(1)
		}

		slog.Info("Starting remote_write client", slog.String("interval", cfg.Cache.String()))
		err = rwClient.Run(cfg.Cache)
		if err != nil {
			slog.Error("Failed to start remote write client", "err", err)
			os.Exit(1)
		}
		defer rwClient.Stop()
	}

	server := createServer(cfg.Port, reg)

	slog.Info("Starting http server", slog.String("addr", server.Addr))
	err = server.ListenAndServe()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("Failed to start http server", "err", err)
		os.Exit(1)
	}
}
