package oracle

import (
	"database/sql"
	"strings"
)

// NombreRef es el nombre de referencia de una persona, leído de Oracle (solo SELECT).
// Viene de SIS.PACIENTES (campos separados) o, si la cédula no está ahí, de
// SIS.REFERENTES.NOMBRE (un solo campo, en Libre).
type NombreRef struct {
	Paterno, Materno, Primer, Segundo string
	Libre                             string
}

func (n NombreRef) vacio() bool {
	return strings.TrimSpace(n.Paterno+n.Materno+n.Primer+n.Segundo+n.Libre) == ""
}

const (
	qPacientePorCedula = `SELECT TRIM(APELLIDO_PATERNO), TRIM(APELLIDO_MATERNO), TRIM(PRIMER_NOMBRE), TRIM(SEGUNDO_NOMBRE)
		FROM SIS.PACIENTES WHERE CEDULA = :1`
	qPacientePorHC = `SELECT TRIM(APELLIDO_PATERNO), TRIM(APELLIDO_MATERNO), TRIM(PRIMER_NOMBRE), TRIM(SEGUNDO_NOMBRE)
		FROM SIS.PACIENTES WHERE NUMERO_HC = :1`
	qReferente = `SELECT TRIM(NOMBRE) FROM SIS.REFERENTES
		WHERE PCN_NUMERO_HC = :1 AND TRIM(CEDULA) = :2 AND NOMBRE IS NOT NULL`
)

func scanPaciente(row *sql.Row) (NombreRef, bool, error) {
	var a, b, c, d sql.NullString
	if err := row.Scan(&a, &b, &c, &d); err != nil {
		if err == sql.ErrNoRows {
			return NombreRef{}, false, nil
		}
		return NombreRef{}, false, err
	}
	n := NombreRef{Paterno: a.String, Materno: b.String, Primer: c.String, Segundo: d.String}
	return n, !n.vacio(), nil
}

// GetNombresRef devuelve el nombre de referencia de cada cédula que se consulta en el trámite.
// Orden de búsqueda: SIS.PACIENTES por cédula; para el titular, SIS.PACIENTES por historia
// clínica (DIG_HC); para los demás, SIS.REFERENTES del paciente. Una cédula sin nombre en
// ninguna fuente no aparece en el mapa ("sin referencia").
func GetNombresRef(db *sql.DB, t *Tramite) (map[string]NombreRef, error) {
	out := make(map[string]NombreRef)
	titular := strings.TrimSpace(t.DIG_CEDULA)
	for _, ced := range t.cedulasConsulta() {
		n, ok, err := scanPaciente(db.QueryRow(qPacientePorCedula, ced))
		if err != nil {
			return out, err
		}
		if !ok && t.DIG_HC.Valid {
			if ced == titular {
				n, ok, err = scanPaciente(db.QueryRow(qPacientePorHC, t.DIG_HC.Int64))
				if err != nil {
					return out, err
				}
			} else {
				var nom sql.NullString
				err := db.QueryRow(qReferente, t.DIG_HC.Int64, ced).Scan(&nom)
				if err != nil && err != sql.ErrNoRows {
					return out, err
				}
				n = NombreRef{Libre: nom.String}
				ok = !n.vacio()
			}
		}
		if ok {
			out[ced] = n
		}
	}
	return out, nil
}
