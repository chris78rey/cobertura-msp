package msp

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// DatosError: la cédula o la fecha impresas en el PDF no son las consultadas (se reintenta).
// No incluye los datos: el mensaje va a los registros.
type DatosError struct{ Campo string }

func (e *DatosError) Error() string {
	return fmt.Sprintf("la %s impresa en el PDF no es la consultada (o no se pudo leer)", e.Campo)
}

var (
	cedulaImpresaRe = regexp.MustCompile(etiquetaCedula + `[^\s:]*\s*:?\s*([0-9A-Z-]+)`)
	fechaImpresaRe  = regexp.MustCompile(`FECHA DE COBERTURA[^:]*:\s*(\d{1,2})\s+(?:DE\s+)?([A-Z]+)\s+(?:DE\s+)?(\d{4})`)
)

// comprobarCedulaFecha exige que el certificado sea de la cédula y la fecha del job. Solo mira
// la primera página y las líneas con su etiqueta: más abajo pueden figurar otras cédulas
// (beneficiarios) y la fecha de la consulta.
func comprobarCedulaFecha(texto string, j Job) error {
	if i := strings.IndexByte(texto, '\f'); i >= 0 {
		texto = texto[:i]
	}
	texto = sinTildesMayus(texto)

	m := cedulaImpresaRe.FindStringSubmatch(texto)
	if m == nil || m[1] != strings.ToUpper(strings.TrimSpace(j.Cedula)) {
		return &DatosError{Campo: "cédula"}
	}
	f := fechaImpresaRe.FindStringSubmatch(texto)
	if f == nil {
		return &DatosError{Campo: "fecha"}
	}
	dia, _ := strconv.Atoi(f[1])
	// El portal escribe el mes en español o en inglés. Un mes desconocido da 0 y no coincide.
	if fmt.Sprintf("%02d-%02d-%s", dia, meses[strings.ToLower(f[2])], f[3]) != j.Fecha {
		return &DatosError{Campo: "fecha"}
	}
	return nil
}
