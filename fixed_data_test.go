package main

import "testing"

func TestWritesToFile(t *testing.T) {
	yes := [][2]string{
		{"py-to-csv", "to_csv(destino, index=False)"},
		{"py-to-csv", `df.to_csv("salida.csv")`},
		{"py-save", "joblib.dump(modelo, destino)"},
		{"py-open-write", `open("a.txt", "w")`},
	}
	no := [][2]string{
		{"py-to-csv", "to_csv(index=False)"},
		{"py-to-csv", "ml.to_csv(index=False)"},
		{"py-to-excel", "to_excel()"},
	}
	for _, c := range yes {
		if !writesToFile(c[0], c[1]) {
			t.Errorf("%s %s writes a file", c[0], c[1])
		}
	}
	for _, c := range no {
		if writesToFile(c[0], c[1]) {
			t.Errorf("%s %s returns text, not a file", c[0], c[1])
		}
	}
}
