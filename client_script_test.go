package main

import "testing"

func TestIsClientScript(t *testing.T) {
	yes := []string{"prueba-api.py", "tests/test_x.py", "scripts/subir.py", "x/notebooks/a.py", "demo_cliente.py", "a/b/ejemplo.js", "n.ipynb", "test_cliente.py"}
	no := []string{"src/main.py", "src/cliente.py", "main.py", "src/pruebas_no.py_x/inferencia.py"}
	for _, p := range yes {
		if !isClientScript(p) {
			t.Errorf("%s should be a client script", p)
		}
	}
	for _, p := range no[:3] {
		if isClientScript(p) {
			t.Errorf("%s should not be a client script", p)
		}
	}
}
