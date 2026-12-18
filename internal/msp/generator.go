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
	dryRun      bool // solo pruebas: llena el formulario pero no consulta
	slots       []*slot

	// Validacion: umbrales e intentos de la comprobación del nombre de cada PDF.
	Validacion ValidacionCfg
	// Recargar: en vez de abrir una ventana nueva (contexto de navegador nuevo) para cada
	// consulta, recarga la URL en la misma ventana tras borrar su almacenamiento. Es algo más
	// rápido; lo seguro (por defecto) es la ventana nueva.
	Recargar bool
	// SinCacheLogos: no entregar los logos desde la memoria del programa (ver logos.go).
	SinCacheLogos bool
}

// slot es un puesto de trabajo de GenerateBatch. La ventana NO se reutiliza entre consultas
// (ver tryJob); lo que sí se recuerda es el nombre y la cédula del último PDF aceptado, para
// detectar que el siguiente PDF repita el nombre con otra cédula.
type slot struct {
	tab        *tab
	prevClave  string
	prevCedula string
}

func NewGenerator(outputDir string, browser *rod.Browser) *Generator {
	os.MkdirAll(outputDir, 0755)
	return &Generator{OutputDir: outputDir, MaxRetries: 4, browser: browser, Validacion: DefaultValidacion()}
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

// tab es una ventana con su propio contexto de navegador (cookies aisladas): el sitio guarda
// el token del captcha en una cookie y, si las pestañas la comparten, se pisan entre sí.
type tab struct {
	page   *rod.Page
	ctx    *rod.Browser
	router *rod.HijackRouter // entrega los logos desde memoria (nil si no está activo)
}

func (t *tab) close() {
	if t == nil {
		return
	}
	if t.router != nil {
		_ = t.router.Stop()
	}
	_ = t.page.Close()
	_ = t.ctx.Close()
}

// SetOutputDir cambia el directorio donde se guardan los PDFs.
func (g *Generator) SetOutputDir(dir string) {
	os.MkdirAll(dir, 0755)
	g.OutputDir = dir
}

func (g *Generator) CloseTabs() {
	for _, s := range g.slots {
		s.tab.close()
		s.tab = nil
	}
}

func (g *Generator) Close() {
	g.CloseTabs()
	if g.ownsBrowser && g.browser != nil {
		g.browser.Close()
	}
}

// Job es una consulta (cédula + fecha DD-MM-YYYY) que se guarda como CC_<PDFNum>.pdf.
type Job struct {
	Cedula string
	Fecha  string
	PDFNum int

	Tramite int64       // solo para los registros (0 = consulta suelta)
	Ref     *RefNombre  // nombre de referencia de la persona consultada (nil = sin referencia)
	Otros   []RefNombre // nombres de referencia de las demás personas del mismo trámite
	// ForzarNombre: aceptar el PDF aunque la validación del nombre lo rechace (queda
	// registrado como FORZADO). Solo para casos revisados a mano.
	ForzarNombre bool
	// SinNombre (pestaña «Por lista»): el nombre no bloquea el PDF, solo genera un aviso. A
	// cambio se exige que la cédula y la fecha impresas sean las consultadas.
	SinNombre bool
}

type Result struct {
	Cedula  string
	Fecha   string
	PDFNum  int
	Tramite int64
	PDFPath string
	Error   error
	Retries int

	Validacion string  // estado de la validación del nombre (Val*) si el PDF se aceptó
	Puntaje    float64 // puntaje del nombre contra la referencia; -1 si no se calculó
	Rechazos   int     // PDFs descartados por su nombre antes del resultado final
}

// SiteError es un mensaje que el sitio del MSP muestra en un diálogo.
type SiteError struct{ Msg string }

func (e *SiteError) Error() string { return "mensaje del sitio: " + e.Msg }

var errNoData = errors.New("no data")

const (
	maxSiteErrs  = 3
	resultWait   = 20 * time.Second
	pollInterval = 150 * time.Millisecond
)

func (g *Generator) GenerateOne(cedula, fecha string, pdfNum int) *Result {
	rs := g.GenerateBatch([]Job{{Cedula: cedula, Fecha: fecha, PDFNum: pdfNum}}, 1, nil)
	return &rs[0]
}

// GenerateBatch procesa los jobs con `tabs` puestos en paralelo. Cada consulta se hace en una
// página recién cargada: la ventana NO se reutiliza entre consultas y nunca se pulsa "Nueva
// consulta" (el portal conserva el resultado anterior y arma el PDF siguiente con los datos de
// la otra persona). Además, cada PDF se valida por su nombre antes de guardarlo.
// onDone (opcional) se llama al terminar cada job, desde la goroutine del puesto.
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
	for len(g.slots) < tabs {
		g.slots = append(g.slots, &slot{})
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for t := 0; t < tabs; t++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sl := g.slots[id]
			for {
				i := int(next.Add(1)) - 1
				if i >= len(jobs) {
					return
				}
				r := g.runJob(sl, jobs[i])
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

// etiqueta identifica un job en los registros SIN datos personales (trámite y n.º de CC).
func (j Job) etiqueta() string {
	if j.Tramite != 0 {
		return fmt.Sprintf("trámite %d CC_%02d", j.Tramite, j.PDFNum)
	}
	return fmt.Sprintf("CC_%02d", j.PDFNum)
}

func (g *Generator) runJob(sl *slot, j Job) Result {
	r := Result{Cedula: j.Cedula, Fecha: j.Fecha, PDFNum: j.PDFNum, Tramite: j.Tramite, Puntaje: -1}
	esperasLimite, siteErrs := 0, 0
	var clavesRechazadas []string
	for attempt := 1; attempt <= g.MaxRetries; attempt++ {
		waitPause()
		r.Retries = attempt
		pdf, err := g.tryJob(sl, j)
		if err == nil && g.dryRun {
			r.PDFPath, r.Error = "dry-run", nil
			return r
		}
		var v veredicto
		var clave string
		if err == nil {
			v, clave, err = g.validarPDF(pdf, j, sl)
		}
		if err == nil && v.Motivo != "" {
			// Rechazo por nombre: contador propio, no consume los reintentos por error.
			r.Rechazos++
			clavesRechazadas = append(clavesRechazadas, clave)
			fmt.Fprintf(os.Stderr, "[MSP] RECHAZO %s intento %d/%d motivo=%s puntaje=%s otro=%s\n",
				j.etiqueta(), r.Rechazos, g.Validacion.MaxRechazos, v.Motivo, fmtPuntaje(v.Puntaje), fmtPuntaje(v.Otro))
			if j.ForzarNombre {
				fmt.Fprintf(os.Stderr, "[MSP] FORZADO %s: se acepta pese al rechazo (%s)\n", j.etiqueta(), v.Motivo)
				v.Estado, v.Motivo = ValForzado, ""
			} else {
				if r.Rechazos >= g.Validacion.MaxRechazos {
					r.Puntaje = v.Puntaje
					r.Error = &NombreError{Motivo: v.Motivo, Puntaje: v.Puntaje, Intentos: r.Rechazos, MismoNombre: todasIguales(clavesRechazadas)}
					return r
				}
				attempt--
				time.Sleep(time.Duration(r.Rechazos) * time.Second)
				continue
			}
		}
		if err == nil {
			path := filepath.Join(g.OutputDir, fmt.Sprintf("CC_%02d.pdf", j.PDFNum))
			if err = writeFileAtomic(path, pdf); err == nil {
				sl.prevClave, sl.prevCedula = clave, j.Cedula
				r.PDFPath, r.Error = path, nil
				r.Validacion, r.Puntaje = v.Estado, v.Puntaje
				if v.Estado != ValCoincide {
					fmt.Fprintf(os.Stderr, "[MSP] AVISO %s aceptado con validación %s (puntaje=%s)\n", j.etiqueta(), v.Estado, fmtPuntaje(v.Puntaje))
				}
				return r
			}
		}
		r.Error = err
		fmt.Fprintf(os.Stderr, "[MSP] %s intento %d/%d falló: %v\n", j.etiqueta(), attempt, g.MaxRetries, err)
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

func fmtPuntaje(p float64) string {
	if p < 0 {
		return "n/d"
	}
	return fmt.Sprintf("%.2f", p)
}

func todasIguales(v []string) bool {
	for _, x := range v {
		if x != v[0] {
			return false
		}
	}
	return true
}

// validarPDF lee el nombre impreso en el PDF y decide si corresponde a la persona del job.
// Un PDF que no se puede leer, o que dice «Servicio no disponible», es un error (se reintenta);
// un PDF sin nombre se acepta.
func (g *Generator) validarPDF(pdf []byte, j Job, sl *slot) (veredicto, string, error) {
	texto, err := textoPDF(pdf)
	if err != nil {
		return veredicto{}, "", fmt.Errorf("no se pudo leer el PDF para validarlo: %w", err)
	}
	// El portal a veces no logra consultar a una institución (casi siempre el IESS) y entrega
	// el certificado con «Servicio no disponible» y sin nombre: no sirve como descargo, así que
	// no se guarda y se reintenta como cualquier otro error.
	if servicioNoDisponible(texto) {
		return veredicto{}, "", ErrServicioNoDisponible
	}
	nombre := ExtraerNombre(texto)
	v := validarNombre(nombre, j, sl.prevClave, sl.prevCedula, g.Validacion)
	if j.SinNombre {
		if err := comprobarCedulaFecha(texto, j); err != nil {
			return veredicto{}, "", err
		}
		if v.Motivo != "" {
			v.Estado, v.Motivo = ValNombreDistinto, ""
		}
	}
	return v, claveNombre(nombre), nil
}

// writeFileAtomic escribe a un temporal y lo renombra: el nombre final nunca queda con un
// PDF a medias ni con uno que no pasó la validación.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename: %w", err)
	}
	return nil
}

// tryJob hace UNA consulta en una página recién cargada y devuelve el PDF en memoria (sin
// guardarlo). La ventana se cierra al terminar, haya ido bien o mal.
func (g *Generator) tryJob(sl *slot, j Job) (pdf []byte, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("panic: %v", rec)
		}
		// Nunca se deja una página con un resultado: la siguiente consulta empieza limpia.
		if !g.Recargar || err != nil {
			sl.tab.close()
			sl.tab = nil
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := g.freshPage(sl); err != nil {
		return nil, err
	}
	page := sl.tab.page.Context(ctx)

	// Página recién cargada: no puede haber resultado ni diálogo previos.
	if !waitJS(page, `() => !document.querySelector('embed[src^="blob:"]') && !document.querySelector('[role=dialog]') && document.querySelectorAll('input').length >= 2`, 8*time.Second) {
		st, _ := page.Eval(`() => 'inputs=' + document.querySelectorAll('input').length + ' embed=' + !!document.querySelector('embed') + ' dialog=' + (document.querySelector('[role=dialog]')?.innerText || '').replace(/\s+/g, ' ').slice(0, 120) + ' hidden=' + document.hidden + ' rs=' + document.readyState`)
		estado := ""
		if st != nil {
			estado = st.Value.Str()
		}
		return nil, fmt.Errorf("el formulario no quedó listo (%s)", estado)
	}

	if err := fillInput(page, 0, j.Cedula); err != nil {
		return nil, fmt.Errorf("cédula: %w", err)
	}
	// El campo de fecha es de solo selección: se elige con el calendario.
	if err := pickDateCalendar(page, j.Fecha); err != nil {
		return nil, err
	}
	const consultarListo = `() => { const b = [...document.querySelectorAll('button')].find(b => b.innerText.trim().toLowerCase() === 'consultar'); return !!b && !b.disabled; }`
	if !waitJS(page, consultarListo, 3*time.Second) {
		return nil, errors.New("botón Consultar deshabilitado")
	}
	if g.dryRun {
		return nil, nil
	}
	if _, e := page.Eval(`() => [...document.querySelectorAll('button')].find(b => b.innerText.trim().toLowerCase() === 'consultar').click()`); e != nil {
		return nil, fmt.Errorf("consultar click: %w", e)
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
func (g *Generator) waitResult(page *rod.Page, j Job) ([]byte, error) {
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
			return fetchPDF(page)
		case last == "NO_DATA":
			return nil, errNoData
		case strings.HasPrefix(last, "LIMIT:"):
			return nil, &LimitError{Msg: strings.TrimPrefix(last, "LIMIT:")}
		case strings.HasPrefix(last, "MSG:"):
			return nil, &SiteError{Msg: strings.TrimPrefix(last, "MSG:")}
		}
	}
	return nil, fmt.Errorf("timeout esperando MSP (último estado: %s)", last)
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

	// Navegar según el mes que MUESTRA el calendario (no se asume cuál es).
	for step := 0; ; step++ {
		hdr := calendarHeader(page)
		y, m, ok := parseMonthYear(hdr)
		if !ok {
			return fmt.Errorf("no se pudo leer el mes del calendario (%q)", hdr)
		}
		diff := (targetYear-y)*12 + targetMonth - m
		if diff == 0 {
			break
		}
		if step >= 60 {
			return errors.New("no se pudo llegar al mes pedido")
		}
		arrow := 0
		if diff > 0 {
			arrow = 1
		}
		page.Eval(`(arrow) => {
			const arrows = document.querySelector('.MuiDialog-root').querySelectorAll('.MuiPickersArrowSwitcher-root svg');
			if (arrows.length >= 2) arrows[arrow].closest('button')?.click();
		}`, arrow)
		waitJS(page, fmt.Sprintf(`() => (document.querySelector('.MuiDialog-root')?.innerText || '') !== '' && %s() !== %q`, calendarHeaderJSFn, hdr), 2*time.Second)
	}
	page.Eval(`(day) => {
		const dialog = document.querySelector('.MuiDialog-root');
		for (const btn of dialog.querySelectorAll('.MuiPickersDay-root, button')) {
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

const calendarHeaderJSFn = `(() => { const d = document.querySelector('.MuiDialog-root'); if (!d) return ''; const h = d.querySelector('.MuiPickersCalendarHeader-label, .MuiPickersCalendarHeader-labelContainer'); const t = (h ? h.innerText : d.innerText).toLowerCase(); const m = t.match(/(enero|febrero|marzo|abril|mayo|junio|julio|agosto|septiembre|setiembre|octubre|noviembre|diciembre|january|february|march|april|may|june|july|august|september|october|november|december)\s*(?:de\s*)?(\d{4})/); return m ? m[1] + ' ' + m[2] : ''; })`

func calendarHeader(page *rod.Page) string {
	v, err := page.Eval("() => " + calendarHeaderJSFn + "()")
	if err != nil {
		return ""
	}
	return v.Value.Str()
}

var meses = map[string]int{
	"enero": 1, "febrero": 2, "marzo": 3, "abril": 4, "mayo": 5, "junio": 6, "julio": 7, "agosto": 8,
	"septiembre": 9, "setiembre": 9, "octubre": 10, "noviembre": 11, "diciembre": 12,
	"january": 1, "february": 2, "march": 3, "april": 4, "may": 5, "june": 6, "july": 7, "august": 8,
	"september": 9, "october": 10, "november": 11, "december": 12,
}

func parseMonthYear(h string) (year, month int, ok bool) {
	f := strings.Fields(h)
	if len(f) != 2 {
		return 0, 0, false
	}
	m, found := meses[f[0]]
	y, err := strconv.Atoi(f[1])
	return y, m, found && err == nil
}

// El sitio responde 503 si varias páginas cargan a la vez: las cargas se hacen de a una.
var loadMu sync.Mutex

const siteBusyJS = `() => /^\s*503|Temporarily Unavailable|Too Many Requests|^\s*502|^\s*504/i.test(document.title)`
const formReadyJS = `() => document.querySelectorAll('input').length >= 2`

// freshPage deja en el puesto una página del portal RECIÉN CARGADA. Por defecto cierra la
// ventana anterior y abre otra en un contexto de navegador nuevo (nada sobrevive: ni memoria
// de la página, ni cookies, ni almacenamiento). Con Recargar, borra el almacenamiento del
// sitio y recarga la URL en la misma ventana. Las cargas van de a una (loadMu).
func (g *Generator) freshPage(sl *slot) error {
	loadMu.Lock()
	defer loadMu.Unlock()
	if sl.tab != nil && g.Recargar {
		p := sl.tab.page
		_ = proto.StorageClearDataForOrigin{Origin: strings.TrimSuffix(MSPURL, "/"), StorageTypes: "all"}.Call(p)
		if err := p.Navigate(MSPURL); err == nil {
			if err := waitPortal(p); err == nil {
				return nil
			}
		}
	}
	sl.tab.close()
	sl.tab = nil
	t, err := g.openTab()
	if err != nil {
		return err
	}
	sl.tab = t
	return nil
}

// openTab abre una ventana propia (una pestaña en segundo plano se estrangula y el calendario
// no avanza) en un contexto de navegador nuevo y espera el formulario. Requiere loadMu.
func (g *Generator) openTab() (*tab, error) {
	ib, err := g.browser.Incognito() // contexto propio: cookies/sesión aisladas
	if err != nil {
		return nil, fmt.Errorf("contexto aislado: %w", err)
	}
	p, err := ib.Page(proto.TargetCreateTarget{URL: MSPURL, NewWindow: true})
	if err != nil {
		_ = ib.Close()
		return nil, fmt.Errorf("open page: %w", err)
	}
	t := &tab{page: p, ctx: ib}
	if !g.SinCacheLogos {
		t.router = serveLogos(p)
	}
	_ = proto.EmulationSetFocusEmulationEnabled{Enabled: true}.Call(p)
	if err := waitPortal(p); err != nil {
		t.close()
		return nil, err
	}
	return t, nil
}

// waitPortal espera a que la página (ya navegando al portal) muestre el formulario; ante un
// 503 recarga con espera creciente.
func waitPortal(p *rod.Page) error {
	var last string
	for try := 0; try < 8; try++ {
		if try > 0 {
			time.Sleep(time.Duration(try) * 1500 * time.Millisecond)
			if err := p.Navigate(MSPURL); err != nil {
				return fmt.Errorf("navigate: %w", err)
			}
		}
		cp := p.Timeout(40 * time.Second)
		if err := cp.WaitLoad(); err != nil {
			last = "wait load: " + err.Error()
			continue
		}
		if waitJS(cp, `() => (`+formReadyJS+`)() || (`+siteBusyJS+`)()`, 25*time.Second) {
			if v, err := cp.Eval(formReadyJS); err == nil && v.Value.Bool() {
				return preloadImages(p)
			}
			last = "el sitio respondió 503"
			continue
		}
		last = "el formulario no apareció"
	}
	return fmt.Errorf("no se pudo abrir el sitio: %s", last)
}

// Antes de consultar se comprueba que la página puede obtener los 3 logos del certificado (de
// la memoria del programa, ver logos.go, o del sitio). Si no, no se gasta la consulta: el PDF
// saldría sin logos y habría que descartarlo.
const preloadImagesJS = `async () => {
	const urls = ['/logomsp.jpg', '/escudo.jpg', '/logorpis.jpg'];
	const una = async u => {
		for (let i = 0; i < 4; i++) {
			try {
				const r = await fetch(u);
				if (r.ok && (await r.blob()).size > 500) return true;
			} catch (e) {}
			await new Promise(r => setTimeout(r, 700 * (i + 1)));
		}
		return false;
	};
	return (await Promise.all(urls.map(una))).filter(x => x).length;
}`

func preloadImages(p *rod.Page) error {
	v, err := p.Timeout(40 * time.Second).Eval(preloadImagesJS)
	if err != nil {
		return fmt.Errorf("precarga de logos: %w", err)
	}
	if n := v.Value.Int(); n < expectedPDFImages {
		return fmt.Errorf("el sitio no entregó los logos del certificado (%d de %d)", n, expectedPDFImages)
	}
	return nil
}
