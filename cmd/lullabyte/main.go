// Command lullabyte runs either side of the baby monitor.
//
//	lullabyte camera                  run the camera role (ffmpeg supervisor)
//	lullabyte monitor                 run the monitor role (UI server, watchdog, alarm)
//	lullabyte devices                 list cameras and microphones
//	lullabyte devices --pick video    print the only camera, or fail with a list
//	lullabyte devices --pick audio    print the only microphone, or fail with a list
//	lullabyte version
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"lullabyte/internal/camera"
	"lullabyte/internal/config"
	"lullabyte/internal/monitor"
	"lullabyte/web"
)

var version = "dev"

const usage = `usage: lullabyte <command>

commands:
  camera                  run the camera role
  monitor                 run the monitor role
  devices                 list cameras and microphones
  devices --pick video    print the only camera's path, or list candidates and exit 2
  devices --pick audio    print the only microphone's id, or list candidates and exit 2
  version                 print the version

Config is read from ` + config.DefaultPath + ` (override with LULLABYTE_CONFIG),
then LULLABYTE_* environment variables.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	var err error
	switch os.Args[1] {
	case "camera":
		err = runCamera(log)
	case "monitor":
		err = runMonitor(log)
	case "devices":
		os.Exit(runDevices(os.Args[2:]))
	case "version", "--version":
		fmt.Println(version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil {
		log.Error(err.Error())
		os.Exit(1)
	}
}

func loadConfig() (config.Config, error) {
	path := os.Getenv("LULLABYTE_CONFIG")
	if path == "" {
		path = config.DefaultPath
	}
	return config.Load(path)
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
}

func runCamera(log *slog.Logger) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if cfg.VideoDevice == "" {
		return errors.New("LULLABYTE_VIDEO_DEVICE is not set; redeploy, or run `lullabyte devices` and set it in " + config.DefaultPath)
	}
	if cfg.AudioDevice == "" {
		return errors.New("LULLABYTE_AUDIO_DEVICE is not set (use none for video only); redeploy, or run `lullabyte devices` and set it in " + config.DefaultPath)
	}
	log.Info("lullabyte camera starting", "version", version, "video", cfg.VideoDevice, "audio", cfg.AudioDevice,
		"size", fmt.Sprintf("%dx%d", cfg.VideoWidth, cfg.VideoHeight), "fps", cfg.VideoFPS, "format", cfg.VideoFormat)
	ctx, stop := signalContext()
	defer stop()
	go camera.WatchThrottled(ctx, log, 30*time.Second)
	camera.NewSupervisor(cfg, log).Run(ctx)
	return nil
}

func runMonitor(log *slog.Logger) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	log.Info("lullabyte monitor starting", "version", version, "whep", cfg.WHEPURL, "listen", cfg.ListenAddr)

	opts := monitor.Options{
		Config: cfg,
		Log:    log,
		Web:    web.FS,
		Tone:   monitor.NewTone(cfg.AlarmDevice, log),
		Volume: monitor.NewMixer(cfg.MixerCard, cfg.MixerControl),
	}
	if bl, err := monitor.FindBacklight(cfg.Backlight); err != nil {
		log.Warn("no backlight control; screen will stay on", "err", err)
	} else {
		log.Info("backlight", "dir", bl.Dir)
		opts.Backlight = bl
	}
	m := monitor.New(opts)

	ctx, stop := signalContext()
	defer stop()
	go m.Run(ctx)

	srv := &http.Server{Addr: cfg.ListenAddr, Handler: m.Handler(), ReadHeaderTimeout: 5 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
		return nil
	}
}

func runDevices(args []string) int {
	l := camera.SystemLister()
	if len(args) == 0 {
		v, err := l.Video()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		a, err := l.Audio()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Print(camera.FormatList(v, a))
		return 0
	}
	if len(args) != 2 || args[0] != "--pick" || (args[1] != "video" && args[1] != "audio") {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	var picked string
	var err error
	if args[1] == "video" {
		var v []camera.VideoDevice
		if v, err = l.Video(); err == nil {
			picked, err = camera.PickVideo(v)
		}
	} else {
		var a []camera.AudioDevice
		if a, err = l.Audio(); err == nil {
			picked, err = camera.PickAudio(a)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		var pe *camera.PickError
		if errors.As(err, &pe) {
			return 2
		}
		return 1
	}
	fmt.Println(picked)
	return 0
}
