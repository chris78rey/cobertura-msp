package msp

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod"
)

// El sitio arma el certificado en el navegador con 3 imágenes suyas. Cuando está saturado no
// logra bajarlas y genera el PDF sin ellas, sin avisar. Como cada consulta usa una página
// nueva (sin caché del navegador), el programa baja esas 3 imágenes del propio sitio, las
// guarda en memoria y se las entrega al navegador cuando la página las pide: son los mismos
// bytes del portal, pero el PDF deja de depender de que el sitio responda en ese instante.
var logoPaths = []string{"/logomsp.jpg", "/escudo.jpg", "/logorpis.jpg"}

const logosTTL = 6 * time.Hour

var logos struct {
	mu    sync.Mutex
	data  map[string][]byte
	when  time.Time
	retry time.Time // no reintentar la descarga antes de este momento
}

func fetchLogo(path string) ([]byte, error) {
	req, err := http.NewRequest("GET", strings.TrimSuffix(MSPURL, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 || len(b) < 500 || !bytes.HasPrefix(b, []byte{0xFF, 0xD8, 0xFF}) {
		return nil, fmt.Errorf("%s: respuesta %d, %d bytes, no es un JPEG", path, resp.StatusCode, len(b))
	}
	return b, nil
}

// cachedLogos devuelve las 3 imágenes (descargándolas si hace falta) o nil si no se pudo.
func cachedLogos() map[string][]byte {
	logos.mu.Lock()
	defer logos.mu.Unlock()
	now := time.Now()
	if logos.data != nil && now.Sub(logos.when) < logosTTL {
		return logos.data
	}
	if now.Before(logos.retry) {
		return logos.data // puede ser una copia vencida: sigue siendo mejor que nada
	}
	fresh := make(map[string][]byte, len(logoPaths))
	for _, p := range logoPaths {
		var b []byte
		var err error
		for try := 0; try < 3 && b == nil; try++ {
			if b, err = fetchLogo(p); err != nil {
				time.Sleep(time.Duration(try+1) * time.Second)
			}
		}
		if b == nil {
			fmt.Fprintf(os.Stderr, "[MSP] AVISO no se pudo descargar el logo %s: %v\n", p, err)
			logos.retry = now.Add(2 * time.Minute)
			return logos.data
		}
		fresh[p] = b
	}
	logos.data, logos.when = fresh, now
	return logos.data
}

// serveLogos hace que la página reciba los logos desde la memoria del programa. Devuelve el
// enrutador (hay que detenerlo al cerrar la página) o nil si no hay copia de los logos.
func serveLogos(p *rod.Page) *rod.HijackRouter {
	data := cachedLogos()
	if data == nil {
		return nil
	}
	router := p.HijackRequests()
	for path, b := range data {
		body := b
		if err := router.Add("*"+path, "", func(h *rod.Hijack) {
			h.Response.SetHeader("Content-Type", "image/jpeg", "Cache-Control", "public, max-age=3600", "Access-Control-Allow-Origin", "*")
			h.Response.SetBody(body)
		}); err != nil {
			_ = router.Stop()
			return nil
		}
	}
	go router.Run()
	return router
}
