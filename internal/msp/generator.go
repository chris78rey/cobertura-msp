package msp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/proto"
)

type Generator struct {
	OutputDir   string
	MaxRetries  int
	browser     *rod.Browser
	ownsBrowser bool
}

func NewGenerator(outputDir string, browser *rod.Browser) *Generator {
	os.MkdirAll(outputDir, 0755)
	return &Generator{OutputDir: outputDir, MaxRetries: 4, browser: browser}
}

func (g *Generator) Start() error {
	if g.browser != nil {
		return nil
	}
	b, err := StartBrowser()
	if err != nil {
		return err
	}
	g.browser = b
	g.ownsBrowser = true
	return nil
}

func (g *Generator) Close() {
	if g.ownsBrowser && g.browser != nil {
		g.browser.Close()
	}
}

// Job es una consulta (cédula + fecha DD-MM-YYYY) que se guarda como CC_<PDFNum>.pdf.
type Job struct {
	Cedula string
	Fecha  string
	PDFNum int
}

type Result struct {
	Cedula  string
	Fecha   string
	PDFNum  int
	PDFPath string
	Error   error
	Retries int
}

// SiteError es un mensaje que el sitio del MSP muestra en un diálogo.
type SiteError struct{ Msg string }

func (e *SiteError) Error() string { return "mensaje del sitio: " + e.Msg }

var errNoData = errors.New("no data")

const (
	maxSiteErrs  = 3
	resultWait   = 40 * time.Second
	pollInterval = 150 * time.Millisecond
)

func (g *Generator) GenerateOne(cedula, fecha string, pdfNum int) *Result {
	rs := g.GenerateBatch([]Job{{cedula, fecha, pdfNum}}, 1, nil)
	return &rs[0]
}

// GenerateBatch procesa los jobs con `tabs` pestañas en paralelo. Cada pestaña se reutiliza
// entre consultas ("Nueva consulta") y solo se reabre si hubo un error. onDone (opcional)
// se llama al terminar cada job, desde la goroutine de la pestaña.
func (g *Generator) GenerateBatch(jobs []Job, tabs int, onDone func(Result)) []Result {
	results := make([]Result, len(jobs))
	if len(jobs) == 0 {
		return results
	}
	if tabs < 1 {
		tabs = 1
	}
	if tabs > len(jobs) {
		tabs = len(jobs)
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for t := 0; t < tabs; t++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			time.Sleep(time.Duration(id) * 400 * time.Millisecond) // arranque escalonado
			var page *rod.Page
			defer func() {
				if page != nil {
					_ = page.Close()
				}
			}()
			for {
				i := int(next.Add(1)) - 1
				if i >= len(jobs) {
					return
				}
				r := g.runJob(&page, jobs[i])
				results[i] = r
				if onDone != nil {
					onDone(r)
				}
			}
		}(t)
	}
	wg.Wait()
	return results
}

func (g *Generator) runJob(pp **rod.Page, j Job) Result {
	r := Result{Cedula: j.Cedula, Fecha: j.Fecha, PDFNum: j.PDFNum}
	esperasLimite, siteErrs := 0, 0
	for attempt := 1; attempt <= g.MaxRetries; attempt++ {
		waitPause()
		r.Retries = attempt
		path, err := g.tryJob(pp, j)
		if err == nil {
			r.PDFPath, r.Error = path, nil
			return r
		}
		r.Error = err
		fmt.Fprintf(os.Stderr, "[MSP] %s intento %d/%d falló: %v\n", j.Cedula, attempt, g.MaxRetries, err)
		// Ante cualquier error se descarta la pestaña: la siguiente consulta abre una limpia.
		if *pp != nil {
			_ = (*pp).Close()
			*pp = nil
		}
		var le *LimitError
		var se *SiteError
		switch {
		case errors.Is(err, errNoData):
			return r
		case errors.As(err, &le):
			// Límite del sitio: pausa global y NO cuenta como intento.
			esperasLimite++
			if esperasLimite > maxEsperasLimite {
				r.Error = fmt.Errorf("límite del sitio persistente: %s", le.Msg)
				return r
			}
			registerPause(le.Msg)
			attempt--
		case errors.As(err, &se):
			siteErrs++
			if siteErrs >= maxSiteErrs {
				return r
			}
			time.Sleep(time.Duration(attempt) * time.Second)
		default:
			time.Sleep(time.Duration(attempt) * time.Second)
		}
	}
	return r
}

func (g *Generator) tryJob(pp **rod.Page, j Job) (path string, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("panic: %v", rec)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if *pp == nil {
		p, e := g.browser.Page(proto.TargetCreateTarget{URL: MSPURL})
		if e != nil {
			return "", fmt.Errorf("open page: %w", e)
		}
		*pp = p
		if e := p.Context(ctx).WaitLoad(); e != nil {
			return "", fmt.Errorf("wait load: %w", e)
		}
	}
	page := (*pp).Context(ctx)

	// Dejar el formulario limpio: si hay resultado previo, "Nueva consulta".
	if _, e := page.Eval(`() => { const b = [...document.querySelectorAll('button')].find(b => b.innerText.trim().toLowerCase() === 'nueva consulta'); if (b) b.click(); }`); e != nil {
		return "", fmt.Errorf("nueva consulta: %w", e)
	}
	if !waitJS(page, `() => !document.querySelector('embed[src^="blob:"]') && !document.querySelector('[role=dialog]') && document.querySelectorAll('input').length >= 2`, 15*time.Second) {
		return "", errors.New("el formulario no quedó listo")
	}

	if err := fillInput(page, 0, j.Cedula); err != nil {
		return "", fmt.Errorf("cédula: %w", err)
	}
	// El campo de fecha es de solo selección: se elige con el calendario.
	if err := pickDateCalendar(page, j.Fecha); err != nil {
		return "", err
	}
	const consultarListo = `() => { const b = [...document.querySelectorAll('button')].find(b => b.innerText.trim().toLowerCase() === 'consultar'); return !!b && !b.disabled; }`
	if !waitJS(page, consultarListo, 3*time.Second) {
		return "", errors.New("botón Consultar deshabilitado")
	}
	if _, e := page.Eval(`() => [...document.querySelectorAll('button')].find(b => b.innerText.trim().toLowerCase() === 'consultar').click()`); e != nil {
		return "", fmt.Errorf("consultar click: %w", e)
	}
	return g.waitResult(page, j)
}

// fillInput borra el contenido del input idx y escribe el texto (como un usuario).
func fillInput(page *rod.Page, idx int, text string) error {
	els, err := page.Elements("input")
	if err != nil || len(els) <= idx {
		return fmt.Errorf("input %d no encontrado: %v", idx, err)
	}
	el := els[idx]
	if err := el.Focus(); err != nil {
		return err
	}
	if err := el.SelectAllText(); err != nil {
		return err
	}
	if err := page.Keyboard.Type(input.Backspace); err != nil {
		return err
	}
	return el.Input(text)
}

func waitJS(page *rod.Page, fn string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if v, err := page.Eval(fn); err == nil && v.Value.Bool() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// waitResult espera el PDF (blob) o un mensaje del sitio.
func (g *Generator) waitResult(page *rod.Page, j Job) (string, error) {
	deadline := time.Now().Add(resultWait)
	var last string
	for time.Now().Before(deadline) {
		time.Sleep(pollInterval)
		v, err := page.Eval(`() => {
			const body = document.body.innerText || '';
			const flat = t => t.replace(/\s+/g, ' ').trim().slice(0, 300);
			if (/mite de consultas/i.test(body)) return 'LIMIT:' + flat(body);
			const d = document.querySelector('[role=dialog]');
			if (d && !d.querySelector('.MuiPickersArrowSwitcher-root, .MuiDateCalendar-root, .MuiDayCalendar-root, .MuiPickersCalendarHeader-root')) {
				const m = flat(d.innerText);
				if (m) return 'MSG:' + m;
			}
			const e = document.querySelector('embed');
			if (e && e.src && e.src.startsWith('blob:')) return 'PDF_FOUND';
			if (body.includes('no registra') || body.includes('No se encontr')) return 'NO_DATA';
			return 'WAIT';
		}`)
		if err != nil {
			last = "EVAL_ERR"
			continue
		}
		last = v.Value.Str()
		switch {
		case last == "PDF_FOUND":
			return savePDF(page, filepath.Join(g.OutputDir, fmt.Sprintf("CC_%02d.pdf", j.PDFNum)))
		case last == "NO_DATA":
			return "", errNoData
		case strings.HasPrefix(last, "LIMIT:"):
			return "", &LimitError{Msg: strings.TrimPrefix(last, "LIMIT:")}
		case strings.HasPrefix(last, "MSG:"):
			return "", &SiteError{Msg: strings.TrimPrefix(last, "MSG:")}
		}
	}
	return "", fmt.Errorf("timeout esperando MSP (último estado: %s)", last)
}

// pickDateCalendar elige la fecha (DD-MM-YYYY) con el calendario y verifica que el campo la tomó.
func pickDateCalendar(page *rod.Page, fecha string) error {
	parts := strings.Split(fecha, "-")
	if len(parts) != 3 {
		return fmt.Errorf("bad date: %s", fecha)
	}
	targetDay := strings.TrimLeft(parts[0], "0")
	targetYear, err := strconv.Atoi(parts[2])
	if err != nil {
		return fmt.Errorf("bad date year: %s", fecha)
	}
	targetMonth, err := strconv.Atoi(parts[1])
	if err != nil || targetMonth < 1 || targetMonth > 12 {
		return fmt.Errorf("bad date month: %s", fecha)
	}
	inputs, err := page.Elements("input")
	if err != nil || len(inputs) < 2 {
		return fmt.Errorf("date input: %v", err)
	}
	if err := inputs[1].Click(proto.InputMouseButtonLeft, 1); err != nil {
		return fmt.Errorf("date click: %w", err)
	}
	if !waitJS(page, `() => !!document.querySelector('.MuiDialog-root .MuiPickersArrowSwitcher-root')`, 4*time.Second) {
		return errors.New("el calendario no se abrió")
	}

	now := time.Now()
	monthDelta := (targetYear-now.Year())*12 + targetMonth - int(now.Month())
	arrowIndex := 0
	if monthDelta > 0 {
		arrowIndex = 1
	} else {
		monthDelta = -monthDelta
	}
	if monthDelta > 0 {
		page.Eval(`(steps, arrowIndex) => {
			const dialog = document.querySelector('.MuiDialog-root');
			const arrows = dialog.querySelectorAll('.MuiPickersArrowSwitcher-root svg');
			if (arrows.length < 2) return;
			const button = arrows[arrowIndex].closest('button');
			for (let i = 0; i < steps; i++) button?.click();
		}`, monthDelta, arrowIndex)
		time.Sleep(150 * time.Millisecond)
	}
	page.Eval(`(day) => {
		const dialog = document.querySelector('.MuiDialog-root');
		for (const btn of dialog.querySelectorAll('button')) {
			if (btn.textContent.trim() === day) { btn.click(); return; }
		}
	}`, targetDay)
	time.Sleep(100 * time.Millisecond)
	page.Eval(`() => {
		const dialog = document.querySelector('.MuiDialog-root');
		if (!dialog) return;
		const buttons = dialog.querySelectorAll('button');
		for (const btn of buttons) {
			const t = btn.textContent.trim().toLowerCase();
			if (t === 'ok' || t === 'aceptar') { btn.click(); return; }
		}
		buttons[buttons.length - 1]?.click();
	}`)
	if !waitJS(page, `() => !document.querySelector('.MuiDialog-root')`, 4*time.Second) {
		return errors.New("el calendario no se cerró")
	}
	v, err := page.Eval(`() => document.querySelectorAll('input')[1]?.value || ''`)
	if err != nil {
		return err
	}
	if got := v.Value.Str(); got != fecha {
		return fmt.Errorf("fecha elegida %q != %q", got, fecha)
	}
	return nil
}
