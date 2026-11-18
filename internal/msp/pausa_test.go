package msp

import (
	"errors"
	"testing"
	"time"
)

func TestRegisterPause(t *testing.T) {
	pauseUntilMs.Store(0)
	if d := registerPause("Ha superado el límite de consultas, intente en 1 hora"); d != 61*time.Minute {
		t.Fatalf("esperaba 61m, obtuve %v", d)
	}
	hasta := pauseUntilMs.Load()
	// una pausa más corta no debe acortar la vigente
	registerPause("Ha superado el límite de consultas")
	if pauseUntilMs.Load() != hasta {
		t.Fatal("la pausa más corta pisó la más larga")
	}
	pauseUntilMs.Store(0)
}

func TestWaitPauseTermina(t *testing.T) {
	pauseUntilMs.Store(time.Now().Add(1500 * time.Millisecond).UnixMilli())
	t0 := time.Now()
	waitPause()
	if time.Since(t0) < time.Second {
		t.Fatal("no esperó")
	}
	pauseUntilMs.Store(0)
}

func TestLimitErrorAs(t *testing.T) {
	var le *LimitError
	if !errors.As(error(&LimitError{Msg: "x"}), &le) {
		t.Fatal("errors.As falló")
	}
}
