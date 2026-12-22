package main

// UI coordinates are normalized against the simulator's logical point
// dimensions. IDB reports these directly or as pixels plus a density.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type idbDescription struct {
	UDID   string `json:"udid"`
	Screen struct {
		Width        int     `json:"width"`
		Height       int     `json:"height"`
		WidthPoints  int     `json:"width_points"`
		HeightPoints int     `json:"height_points"`
		Density      float64 `json:"density"`
	} `json:"screen_dimensions"`
}

func (desc idbDescription) points() (int, int) {
	d := desc.Screen
	if d.WidthPoints > 0 && d.HeightPoints > 0 {
		return d.WidthPoints, d.HeightPoints
	}
	if d.Density > 0 && d.Width > 0 && d.Height > 0 {
		return int(float64(d.Width) / d.Density), int(float64(d.Height) / d.Density)
	}
	return 0, 0
}

func (a *App) iosFallbackScreenPoints(udid string) (int, int) {
	deviceType := ""
	if a != nil && a.appCtx != nil && a.appCtx.AppDB() != nil {
		if sim, _ := dbGetSim(a.appCtx.AppDB(), udid); sim != nil {
			deviceType = strings.ToLower(sim.DeviceType)
		}
	}
	switch {
	case strings.Contains(deviceType, "watch"):
		return 208, 248
	case strings.Contains(deviceType, "apple-tv"):
		return 1920, 1080
	case strings.Contains(deviceType, "ipad"):
		return 1024, 1366
	case strings.Contains(deviceType, "se") || strings.Contains(deviceType, "iphone-8"):
		return 375, 667
	default:
		return 393, 852
	}
}

func (a *App) iosSendInput(udid string, ev inputEvent) error {
	s, release := a.iosInputs.acquire(udid)
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.connect(); err != nil {
		return err
	}
	var w, h int
	if ev.Kind == "tap" || ev.Kind == "swipe" {
		if s.shell != nil {
			w, h = s.shell.device.points()
		} else {
			if s.fallbackSize[0] == 0 {
				desc := describeIDB(s.ctx, udid)
				s.fallbackSize[0], s.fallbackSize[1] = desc.points()
			}
			w, h = s.fallbackSize[0], s.fallbackSize[1]
		}
		if w <= 0 || h <= 0 {
			w, h = a.iosFallbackScreenPoints(udid)
		}
	}
	args, err := idbInputArgs(ev, w, h)
	if err != nil || len(args) == 0 {
		return err
	}
	timeout := 5 * time.Second
	if ev.Kind == "swipe" {
		timeout += time.Duration(ev.DurationMS) * time.Millisecond
	}

	// IDB shell reads exactly one line at a time. Multiline text is always
	// passed as a literal argv value to the single-command client.
	if s.shell == nil || strings.ContainsAny(ev.Text, "\r\n") {
		return idbUI(s.ctx, udid, timeout, args)
	}
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = shellQuote(arg)
	}
	err = s.shell.command("ui "+strings.Join(quoted, " "), timeout, false)
	if err != nil {
		// The event may already have reached the device. Reconnect only for
		// the next command, never replay the current one.
		s.reset()
	}
	return err
}

func idbInputArgs(ev inputEvent, w, h int) ([]string, error) {
	px := func(nx float64) string { return itoa(clampInt(int(nx*float64(w)), 0, w-1)) }
	py := func(ny float64) string { return itoa(clampInt(int(ny*float64(h)), 0, h-1)) }
	switch ev.Kind {
	case "tap":
		return []string{"tap", px(ev.X), py(ev.Y)}, nil
	case "swipe":
		dur := float64(ev.DurationMS) / 1000
		if dur <= 0 {
			dur = 0.2
		}
		return []string{"swipe", px(ev.X), py(ev.Y), px(ev.X2), py(ev.Y2), "--duration", strconv.FormatFloat(dur, 'f', 2, 64)}, nil
	case "key":
		switch strings.ToUpper(ev.Key) {
		case "HOME":
			return []string{"button", "HOME"}, nil
		case "ENTER":
			return []string{"key", "40"}, nil
		case "DEL", "BACKSPACE":
			return []string{"key", "42"}, nil
		case "SIDE_BUTTON", "LOCK", "SIRI":
			return []string{"button", strings.ToUpper(ev.Key)}, nil
		// The tvOS simulator reads the keyboard as a remote.
		case "SELECT":
			return []string{"key", "40"}, nil
		case "MENU":
			return []string{"key", "41"}, nil
		case "RIGHT":
			return []string{"key", "79"}, nil
		case "LEFT":
			return []string{"key", "80"}, nil
		case "DOWN":
			return []string{"key", "81"}, nil
		case "UP":
			return []string{"key", "82"}, nil
		case "BACK", "APP_SWITCH", "RECENTS":
			return nil, nil
		}
		return nil, fmt.Errorf("unknown ios key %q", ev.Key)
	case "text":
		if ev.Text == "" {
			return nil, nil
		}
		if strings.ContainsRune(ev.Text, 0) {
			return nil, errors.New("idb text cannot contain NUL")
		}
		return []string{"text", "--", ev.Text}, nil
	}
	return nil, fmt.Errorf("unknown input kind %q", ev.Kind)
}

func describeIDB(parent context.Context, udid string) idbDescription {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	var d idbDescription
	data, err := exec.CommandContext(ctx, "idb", "describe", "--udid", udid, "--json").Output()
	if err != nil || json.Unmarshal(data, &d) != nil {
		return idbDescription{}
	}
	return d
}

func idbUI(parent context.Context, udid string, timeout time.Duration, args []string) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	// Place the device selector before the "--" terminating text options.
	full := append([]string{"ui", args[0], "--udid", udid}, args[1:]...)
	if err := exec.CommandContext(ctx, "idb", full...).Run(); err != nil {
		return fmt.Errorf("idb ui %s: %w", args[0], err)
	}
	return nil
}
