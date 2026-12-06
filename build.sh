#!/usr/bin/env bash
# Compila patterntree y lo deja como comando de línea. Requiere Go 1.24 y un compilador de C (gcc o clang):
# si no hay ninguno que funcione, instala clang. BIN_DIR cambia dónde queda el comando (por defecto ~/.local/bin).
set -euo pipefail
cd "$(dirname "$0")"

# Paso 1. ¿Hay gcc o clang? Se verifica primero y, si ninguno compila de verdad, se instala clang.
echo "== Compilador de C =="
command -v gcc   && echo "gcc: instalado"   || echo "gcc: NO instalado"
command -v clang && echo "clang: instalado" || echo "clang: NO instalado"

# Versión de cada uno
command -v gcc   >/dev/null && gcc --version   | head -n1
command -v clang >/dev/null && clang --version | head -n1

# Compilador por defecto del sistema (cc suele apuntar a gcc o clang) y su ruta real
command -v cc >/dev/null && { cc --version | head -n1; readlink -f "$(command -v cc)"; }
command -v gcc >/dev/null && readlink -f "$(command -v gcc)"
dpkg -s gcc 2>/dev/null | grep -E '^(Package|Version|Status)' || true   # Debian/Ubuntu
rpm -q gcc 2>/dev/null || true                                           # Fedora/RHEL

# Devuelve 0 si el compilador $1 existe y compila y ejecuta un programa de prueba.
# Los archivos de prueba se borran siempre.
cc_works() {
  command -v "$1" >/dev/null 2>&1 || return 1
  local dir rc; dir="$(mktemp -d)"
  printf '#include <stdio.h>\nint main(void){puts("ok");return 0;}\n' > "$dir/test_cc.c"
  if "$1" "$dir/test_cc.c" -o "$dir/test_cc" >/dev/null 2>&1 && "$dir/test_cc" >/dev/null 2>&1; then rc=0; else rc=1; fi
  rm -rf "$dir"
  return $rc
}

# Instala clang con el gestor de paquetes que haya (con sudo si no somos root).
install_clang() {
  local sudo=""
  [ "$(id -u)" -eq 0 ] || sudo="sudo"
  if   command -v apt-get >/dev/null; then $sudo apt-get update -y && $sudo apt-get install -y clang
  elif command -v dnf     >/dev/null; then $sudo dnf install -y clang
  elif command -v yum     >/dev/null; then $sudo yum install -y clang
  elif command -v pacman  >/dev/null; then $sudo pacman -Sy --noconfirm clang
  elif command -v zypper  >/dev/null; then $sudo zypper install -y clang
  elif command -v apk     >/dev/null; then $sudo apk add clang musl-dev
  elif command -v brew    >/dev/null; then brew install llvm
  else echo "No encontré un gestor de paquetes: instalá gcc o clang a mano." >&2; exit 1
  fi
}

for cc in gcc clang; do
  if cc_works "$cc"; then echo "$cc: compila un programa de prueba"; CC="$cc"; break; fi
  echo "$cc: no compila"
done
if [ -z "${CC:-}" ]; then
  echo "Ni gcc ni clang funcionan: instalo clang…"
  install_clang
  cc_works clang || { echo "clang no quedó funcionando." >&2; exit 1; }
  CC=clang
fi
export CC CGO_ENABLED=1

# Paso 2. Dependencias y compilación.
[ -f go.mod ] || go mod init patterntree
go mod edit -droprequire github.com/smacker/go-tree-sitter/javascript
go mod edit -droprequire github.com/smacker/go-tree-sitter/python
go mod edit -droprequire github.com/smacker/go-tree-sitter/typescript/typescript
go mod edit -droprequire github.com/smacker/go-tree-sitter/typescript/tsx
go get github.com/smacker/go-tree-sitter@v0.0.0-20240827094217-dd81d9e9be82
go mod tidy
go build -o patterntree .
grep tree-sitter go.mod

# Paso 3. Dejar `patterntree` como comando: las reglas van dentro del binario, así que alcanza con copiarlo.
BIN_DIR="${BIN_DIR:-$HOME/.local/bin}"
mkdir -p "$BIN_DIR"
install -m 755 patterntree "$BIN_DIR/patterntree"
echo "Instalado: $BIN_DIR/patterntree"
case ":$PATH:" in
  *":$BIN_DIR:"*) echo "Listo: probá  patterntree --help" ;;
  *) echo "Falta $BIN_DIR en el PATH. Agregalo con:"
     echo "  echo 'export PATH=\"$BIN_DIR:\$PATH\"' >> ~/.bashrc && source ~/.bashrc" ;;
esac
