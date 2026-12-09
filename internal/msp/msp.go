package msp

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
)

const MSPURL = "https://coberturasalud.msp.gob.ec/"

var (
	chromiumOnce sync.Once
	chromiumBin  string
	chromiumErr  error
)

func findChromeIn(root string) string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		candidate := filepath.Join(root, e.Name(), "chrome")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func EnsureChromium() (string, error) {
	chromiumOnce.Do(func() {
		home, _ := os.UserHomeDir()
		cacheDir := filepath.Join(home, ".cache", "cobertura_msp", "chromium")

		fmt.Fprintf(os.Stderr, "[CHROMIUM] Buscando en caché: %s\n", cacheDir)
		if found := findChromeIn(cacheDir); found != "" {
			chromiumBin = found
			fmt.Fprintf(os.Stderr, "[CHROMIUM] ✓ Encontrado: %s\n", found)
			return
		}

		fmt.Fprintf(os.Stderr, "[CHROMIUM] Buscando en default: %s\n", launcher.DefaultBrowserDir)
		if found := findChromeIn(launcher.DefaultBrowserDir); found != "" {
			chromiumBin = found
			fmt.Fprintf(os.Stderr, "[CHROMIUM] ✓ Encontrado en default: %s\n", found)
			return
		}

		fmt.Fprintf(os.Stderr, "[CHROMIUM] Descargando (~150MB)...\n")
		if err := os.MkdirAll(cacheDir, 0755); err != nil {
			chromiumErr = fmt.Errorf("crear caché: %w", err)
			return
		}
		b := launcher.NewBrowser()
		b.RootDir = cacheDir
		bin, err := b.Get()
		if err != nil {
			chromiumErr = fmt.Errorf("descarga chromium: %w", err)
			return
		}
		chromiumBin = bin
		fmt.Fprintf(os.Stderr, "[CHROMIUM] ✓ Descargado: %s\n", bin)
	})
	return chromiumBin, chromiumErr
}

func StartBrowser() (*rod.Browser, error) {
	fmt.Fprintf(os.Stderr, "[BROWSER] Iniciando navegador...\n")
	bin, err := EnsureChromium()
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(os.Stderr, "[BROWSER] Chromium bin: %s\n", bin)

	l := launcher.New().Headless(true).NoSandbox(true).
		Set("disable-gpu").Set("disable-dev-shm-usage").
		Set("js-flags", "--max-old-space-size=128").
		Set("disable-features", "TranslateUI,OptimizationHints")
	if bin != "" {
		l = l.Bin(bin)
	}
	url, err := l.Launch()
	if err != nil {
		return nil, fmt.Errorf("launch: %w", err)
	}
	browser := rod.New().ControlURL(url)
	if err := browser.Connect(); err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	fmt.Fprintf(os.Stderr, "[BROWSER] ✓ Navegador listo\n")
	return browser, nil
}

// LimitError: el sitio del MSP rechazó la consulta por límite de consultas.
type LimitError struct{ Msg string }

func (e *LimitError) Error() string { return "límite de consultas del sitio: " + e.Msg }

// Pausa global (ms epoch): cuando el sitio pone límite se frena a TODOS los workers.
var pauseUntilMs atomic.Int64

func waitPause() {
	for {
		d := pauseUntilMs.Load() - time.Now().UnixMilli()
		if d <= 0 {
			return
		}
		time.Sleep(minDur(time.Duration(d)*time.Millisecond, time.Second))
	}
}

func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

// registerPause fija la pausa global según el mensaje ("1 hora" -> 61 min; si no, 135 s).
func registerPause(msg string) time.Duration {
	dur := 135 * time.Second
	if strings.Contains(msg, "1 hora") {
		dur = 61 * time.Minute
	}
	until := time.Now().Add(dur).UnixMilli()
	for {
		cur := pauseUntilMs.Load()
		if until <= cur {
			return dur
		}
		if pauseUntilMs.CompareAndSwap(cur, until) {
			fmt.Fprintf(os.Stderr, "[MSP] LÍMITE del sitio: %q -> pauso todo %v\n", msg, dur)
			return dur
		}
	}
}

const maxEsperasLimite = 5

// El certificado del MSP lleva 3 imágenes (logo MSP, escudo, logo RPIS). Si alguna no cargó,
// el sitio genera el PDF igual pero sin ella: se rechaza para que la consulta se reintente.
const expectedPDFImages = 3

var pdfImageRe = regexp.MustCompile(`/Subtype\s*/Image\b`)

// countPDFImages cuenta los objetos imagen del PDF (react-pdf los escribe sin comprimir).
func countPDFImages(pdf []byte) int {
	return len(pdfImageRe.FindAll(pdf, -1))
}

// MissingImagesError: el PDF llegó completo pero sin todos los logos.
type MissingImagesError struct{ Got int }

func (e *MissingImagesError) Error() string {
	return fmt.Sprintf("PDF sin logos: %d de %d imágenes", e.Got, expectedPDFImages)
}

func savePDF(page *rod.Page, path string) (string, error) {
	b64Result, err := page.Eval(`async () => {
		const embed = document.querySelector('embed');
		const resp = await fetch(embed.src);
		const blob = await resp.blob();
		const reader = new FileReader();
		const b64 = await new Promise(r => {
			reader.onload = e => r(e.target.result);
			reader.readAsDataURL(blob);
		});
		const comma = b64.indexOf(',');
		return 'SIZE:' + blob.size + '|' + b64.substring(comma + 1);
	}`)
	if err != nil {
		return "", fmt.Errorf("read blob: %w", err)
	}
	b64Str := b64Result.Value.Str()
	if len(b64Str) > 5 && b64Str[:5] == "SIZE:" {
		parts := strings.SplitN(b64Str, "|", 2)
		if len(parts) != 2 {
			return "", fmt.Errorf("malformed b64")
		}
		pdfBytes, err := base64.StdEncoding.DecodeString(parts[1])
		if err != nil {
			return "", fmt.Errorf("decode: %w", err)
		}
		if len(pdfBytes) < 1000 || !bytes.HasPrefix(pdfBytes, []byte("%PDF-")) {
			return "", fmt.Errorf("el blob descargado no es un PDF (%d bytes)", len(pdfBytes))
		}
		if tail := pdfBytes[max(0, len(pdfBytes)-1024):]; !bytes.Contains(tail, []byte("%%EOF")) {
			return "", fmt.Errorf("PDF truncado (sin %%%%EOF)")
		}
		if n := countPDFImages(pdfBytes); n < expectedPDFImages {
			return "", &MissingImagesError{Got: n}
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return "", fmt.Errorf("mkdir: %w", err)
		}
		if err := os.WriteFile(path, pdfBytes, 0644); err != nil {
			return "", fmt.Errorf("write: %w", err)
		}
		return path, nil
	}
	return "", fmt.Errorf("unexpected: %s", b64Str[:min(50, len(b64Str))])
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
