# PatternTree

**PatternTree lee el código de tu Actor de Apify y te dice, con un puntaje de 0 a 8 (un punto por cada uno de los 8 criterios), qué tan liviano y prolijo está.** 8 es la máxima calidad de software; 0 es la más baja.

No ejecuta tu código ni lo modifica: solo lo lee.

> **La idea en una frase.** Un Actor es como un mozo de restaurante: recibe el pedido (el input), se lo pasa a la cocina (tus módulos), trae el plato (el resultado) y nada más. No cocina en la mesa, no compra ingredientes por su cuenta y no se pone a inventar recetas nuevas mientras atiende.

## Índice

1. [Empezá acá: 3 pasos](#1-empezá-acá-3-pasos)
2. [Glosario: las palabras que vas a ver](#2-glosario-las-palabras-que-vas-a-ver)
3. [Qué parte del repo se juzga](#3-qué-parte-del-repo-se-juzga)
4. [Cómo se calcula el puntaje, paso a paso](#4-cómo-se-calcula-el-puntaje-paso-a-paso)
5. [Los 8 criterios, uno por uno](#5-los-8-criterios-uno-por-uno)
6. [Cómo leer el reporte](#6-cómo-leer-el-reporte)
7. [Mi puntaje es bajo: ¿qué arreglo primero?](#7-mi-puntaje-es-bajo-qué-arreglo-primero)
8. [Preguntas frecuentes](#8-preguntas-frecuentes)
9. [SDK, ApifyClient y endpoint propio](#9-sdk-apifyclient-y-endpoint-propio)
10. [Para quien mantiene la herramienta](#10-para-quien-mantiene-la-herramienta)

---

## 1. Empezá acá: 3 pasos

**Paso 1. Compilá** (una sola vez; necesita Go 1.24, un compilador de C (gcc o clang; si no hay ninguno, `build.sh` instala clang) y acceso a `proxy.golang.org`):

```bash
./build.sh
```

`build.sh` primero revisa si tenés `gcc` o `clang` y si compilan; si no, instala `clang`. Al final deja `patterntree` como **comando de línea** (en `~/.local/bin`, o en la carpeta que pongas en `BIN_DIR`), así que se puede correr desde cualquier carpeta. Si ese directorio no está en tu `PATH`, el script te dice cómo agregarlo. Las reglas viajan dentro del binario: no hace falta conservar esta carpeta para usarlo. `patterntree --help` muestra la ayuda.

**Paso 2. Corré la herramienta sobre la carpeta de tu proyecto:**

```bash
patterntree mi-proyecto                    # reporte corto, sin código
patterntree -details mi-proyecto           # reporte largo, con el código y las pruebas
patterntree -rubric mi-proyecto            # en vez de imprimir, guarda los reportes y la rúbrica en ./salida
```

Si no escribís la carpeta, analiza donde estás parado.

**Paso 3. Mirá el puntaje.** Buscá la sección `GRADE`: ahí está el puntaje y una línea por criterio (C1 a C8). Si querés entender cada criterio, seguí en la [sección 5](#5-los-8-criterios-uno-por-uno).

### ¿Qué archivos escribe `-rubric`?

Escribe dentro de la carpeta `salida/` (o la que pongas con `-rubric=carpeta`; se crea si no existe):

| Archivo | Para qué sirve |
|---|---|
| `reporte.txt` y `reporte_detalles.txt` | Los dos reportes del paso 2 |
| `rubrica/00_resumen.csv` | Una fila por criterio con lo que cuesta (0, 0.5 o 1), y la fila TOTAL con los puntos perdidos y el puntaje |
| `rubrica/C1_….csv` … `C8_….csv` | Un CSV por criterio: la regla, lo permitido, lo prohibido, lo que se encontró y el resultado |

### ¿Qué significa el código de salida?

| Código | Qué pasó |
|---|---|
| `0` | Todo normal |
| `1` | Error (la carpeta no existe o las reglas son inválidas) |
| `2` | Algún criterio crítico dio FAIL |

Sirve para frenar un CI o un pre-commit automáticamente.

---

## 2. Glosario: las palabras que vas a ver

| Palabra | Qué es | Ejemplo |
|---|---|---|
| **Actor** | Un programa que corre en Apify. En el repo es la carpeta que tiene `.actor/` al lado del código | `mi-repo/.actor/` + `mi-repo/src/` |
| **SDK de Apify** | La librería `apify` con la que el Actor habla con la plataforma | `Actor.get_input()`, `Actor.push_data(...)` |
| **ApifyClient** | Otra librería, pensada para **llamar a un Actor desde afuera**. Dentro de un Actor no va | `ApifyClient(token).actor("x").call()` |
| **Input / Output** | Lo que entra al Actor y lo que sale | `get_input()` / `push_data()` |
| **Punto de entrada** | El archivo por donde arranca todo (el `main`) | `src/main.py` |
| **Módulo propio** | Un archivo de tu proyecto que el main importa y usa | `from src import limpiar` |
| **Artefacto** | El modelo ya entrenado, guardado en un archivo | `modelo.joblib`, `modelo.pkl` |
| **Hardcodeado** | Un dato escrito a mano dentro del código, en vez de venir del input | una lista con 40 coordenadas |
| **Archivo intermedio** | Un archivo que el Actor escribe en disco en medio del proceso | `df.to_csv("tmp.csv")` |
| **Unidad** | La parte del repo que se evalúa (ver [sección 3](#3-qué-parte-del-repo-se-juzga)) | el Actor |
| **Hallazgo** | Algo concreto que encontró la herramienta, con archivo y línea | `src/main.py:42` |
| **Prueba** | Un hallazgo con archivo, línea y texto: es lo que justifica un FAIL | |
| **Indicio** | Una pista que **no** cambia ningún resultado: solo se anota | `ApifyClient` en un test |

### Los 4 resultados posibles

| Estado | Qué quiere decir | Resta del puntaje |
|---|---|---|
| ✅ **PASS** | Cumple | nada |
| ➖ **NA** | No corresponde (por ejemplo, tu Actor no carga ningún modelo) | nada |
| 🔎 **MANUAL** | La herramienta duda; una persona tiene que mirarlo | medio punto |
| ❌ **FAIL** | Se encontró algo prohibido | un punto |

---

## 3. Qué parte del repo se juzga

**Solo se juzga el Actor**: la carpeta que tiene `.actor/` y todo lo que ese código importa.

```
mi-repo/
├── .actor/            ← marca el Actor
├── src/               ← SE JUZGA
├── main.py            ← SE JUZGA
├── entrenamiento/     ← NO se juzga (si el Actor no lo importa)
└── dashboard/         ← NO se juzga (si no tiene su propio .actor/)
```

Reglas simples:

- Lo que queda **afuera** y que el Actor no importa no recibe hallazgos. Aparece en el índice del reporte y se cuenta en la fila `Outside Actor` del resumen.
- Si ese dashboard o ETL **está montado en Apify** (tiene su propio `.actor/`), es **otro Actor** y se juzga completo.
- Si el Actor **importa** un archivo de afuera, ese archivo pasa a formar parte del Actor y se juzga.
- Un proyecto **sin `.actor/`** se lee entero; si el `.actor/` está en la raíz, la unidad es todo el repo.

---

## 4. Cómo se calcula el puntaje

Empezás con **8** y vas restando según el estado de cada criterio (tabla de la [sección 2](#los-4-resultados-posibles)). Si lo que se resta en total tiene medio punto suelto, se redondea hacia arriba (cuenta como uno entero).

**Ejemplo.** Un Actor tiene 1 MANUAL y 1 FAIL, y el resto en PASS:

> Se resta 0,5 + 1 = 1,5 → se redondea a 2 → 8 − 2 = **6** (2 puntos perdidos)

**Los puntos perdidos son siempre `8 − puntaje`**: un puntaje de 7 perdió 1 punto, uno de 6 perdió 2, uno de 3 perdió 5. El reporte los muestra al lado del puntaje (`Grade 6 of 8 · 2 points lost`) y, en cada criterio, lo que cuesta: `0`, `0.5` (MANUAL) o `1` (FAIL).

Tres cosas para tener en cuenta:

- **Un solo MANUAL ya baja de 8 a 7.** Para un 8 perfecto hay que dejar todo en PASS o NA, incluso lo que la herramienta no puede comprobar sola.
- **Regla de corte:** si **C1 es FAIL**, el puntaje no puede pasar de **3**, aunque todo lo demás esté perfecto. Un main inflado pesa más que cualquier otro defecto.
- **Cada MANUAL es una tarea para una persona**: mirá la línea que marca el reporte y decidí si es un problema real. Si lo es, arreglalo; si no, podés explicarlo en la entrega.

**Otro ejemplo, antes y después de corregir un Actor:**

| Versión | Qué pasó | Costo | Puntaje | Puntos perdidos |
|---|---|---|---|---|
| Original | C1 ❌, C3 ❌, C4 🔎, C5 🔎 | 1 + 1 + 0,5 + 0,5 = 3 → daría 5 | **3** (C1 en FAIL lo limita a 3) | **5** |
| Corregida (scripts delgados, sin bucles anidados, ruta del modelo anclada) | todo ✅ | 0 | **8** | **0** |

---

## 5. Los 8 criterios, uno por uno

Cada criterio tiene el mismo formato: **la idea**, **cómo se ve mal y cómo se ve bien**, **qué hace la herramienta** y **cómo se arregla**.

| | Pregunta | Se cumple cuando… |
|---|---|---|
| **C1** | ¿El main solo reparte el trabajo? | Es corto y llama a módulos propios |
| **C2** | ¿Los datos entran y salen por el SDK? | No hay descargas, datos fijos ni archivos intermedios |
| **C3** | ¿Hay bucles dentro de bucles? | Ninguna función tiene dos niveles de bucle |
| **C4** | ¿El Actor entrena? | Solo carga un modelo ya entrenado |
| **C5** | ¿El modelo se puede verificar? | Ruta segura y se comprueba que exista |
| **C6** | ¿Hay claves a la vista? | Ninguna URL lleva un token real |
| **C7** | ¿Los tests prueban algo real? | Al menos un test usa código del proyecto |
| **C8** | ¿Hay código que sobra? | Sin código muerto ni clases innecesarias |

---

### C1 · El main solo orquesta

**La idea.** El archivo principal es el director de orquesta: indica quién toca y cuándo, pero no toca ningún instrumento.

❌ **Mal:** el main hace todo.

```python
async def main():
    async with Actor:
        data = await Actor.get_input()
        rows = []
        for item in data["items"]:                 # lógica de negocio en el main
            precio = float(item["precio"].replace("$", ""))
            if precio > 100:
                rows.append({"nombre": item["nombre"].strip().lower(), "precio": precio})
        df = pd.DataFrame(rows)                    # cálculo con pandas en el main
        df["z"] = (df.precio - df.precio.mean()) / df.precio.std()
        await Actor.push_data(df.to_dict("records"))
```

✅ **Bien:** el main solo llama a módulos.

```python
async def main():
    async with Actor:
        entrada = await Actor.get_input()
        await Actor.push_data(inferir(limpiar(entrada)))
```

**Qué mide la herramienta (R4):**

- **R4.1** · ❌ más de **30 líneas de lógica propia** en el archivo de entrada (`e5LogicLines`).
- **R4.2** · ❌ más de **3 funciones propias**, sin contar las de entrada (`ownFunctions`).
- **R4.3** · ❌ más de un nivel de bucle (`e4LoopDepth`).
- **R4.4** · ❌ hay lógica pero no importa ni usa ningún módulo del proyecto.
- **R4.5** · 🔎 usa pandas, numpy o sklearn directamente en el main.

**Qué no cuenta como lógica:** una línea que solo llama a un módulo del proyecto (`ml = procesar(crudo)` con `procesar` importado de un módulo propio), el SDK, los logs y los comentarios.

**Cómo se arregla:** mové el cálculo a `src/limpieza.py`, `src/inferencia.py`, etc., y dejá en el main solo las llamadas.

---

### C2 · Datos por el SDK, sin datos fijos ni archivos intermedios

**La idea.** Todo dato debe entrar por el input del SDK (que lo valida) y salir por `push_data`. Si el Actor trae datos por su cuenta, esos datos **se saltean la validación** de la plataforma.

❌ **Mal:**

```python
r = requests.get("https://api.ejemplo.com/precios")       # descarga por fuera del SDK
df = pd.read_csv("https://sitio.com/datos.csv")           # también cuenta
gmaps = googlemaps.Client(key=entrada["google_maps_api_key"])  # datos de afuera
COORDENADAS = [(-34.60, -58.38), (-34.61, -58.40), ...]   # tabla enorme escrita a mano
df.to_csv("intermedio.csv")                               # archivo intermedio en disco
```

✅ **Bien:**

```python
entrada = await Actor.get_input()                  # entra por el SDK
resultado = procesar(entrada["items"])             # se trabaja en memoria
await Actor.push_data(resultado)                   # sale por el SDK
```

**Qué es FAIL (❌) y qué es MANUAL (🔎):**

| ❌ FAIL | 🔎 MANUAL |
|---|---|
| `requests`, `httpx`, `aiohttp`, `urllib`, `fetch`, `axios` para traer datos | Leer un archivo local, una URL o una consulta SQL escritos en el código |
| Una URL externa dentro de una llamada de red, incluso en `pd.read_csv("https://…")` | Una clave o token en el input sin que se vea la llamada al servicio |
| Bibliotecas de servicios de afuera: `googlemaps`, `geopy`, `tweepy`, `yfinance`, `selenium`, `scrapy`, `puppeteer`… | Guardar archivos intermedios en disco (`to_csv("x.csv")`, `joblib.dump`, `write_text`) |
| Una clave de un servicio de afuera en el input (`google_maps_api_key`) **y** una llamada a ese servicio | Una **tabla literal** de números: 15 líneas o más y 20 números o más |
| `ApifyClient` dentro del Actor | |
| Mezclar el SDK con un endpoint propio (FastAPI, Express) | |

**Lo que sí está permitido:**

- Trabajar en memoria: `io.BytesIO`, `df.to_csv()` **sin ruta**, o un `csv.writer` / `json.dump` sobre un `io.StringIO` o `io.BytesIO`.
- `ApifyClient` en tests, `scripts/`, `notebooks/` y archivos `prueba*`.
- El modelo y su catálogo (por ejemplo una lista de categorías) dentro de la carpeta del Actor: **no** cuentan como datos fijos.
- Las listas de palabras, las reglas de negocio y los colores hex (`#RRGGBB`): no son tablas de números.

**Cómo se arregla:** pedí el dato por el input del Actor en vez de descargarlo; borrá los archivos temporales y trabajá en memoria; si necesitás una tabla grande, pasala por el input o guardala en el almacenamiento de Apify.

---

### C3 · Sin bucles anidados

**La idea.** Un bucle dentro de otro bucle crece mucho cuando los datos crecen. Se pide un solo nivel por función.

❌ **Mal** (dos niveles):

```python
def cruzar(filas, marcas):
    for fila in filas:
        for marca in marcas:          # bucle dentro de bucle
            if marca in fila["texto"]:
                fila["marca"] = marca
```

✅ **Bien** (un nivel, con una estructura de búsqueda):

```python
def cruzar(filas, marcas):
    patron = re.compile("|".join(map(re.escape, marcas)))
    for fila in filas:
        hallada = patron.search(fila["texto"])
        fila["marca"] = hallada.group() if hallada else None
```

**Qué mide la herramienta:** la profundidad de bucles de cada función de la unidad. Dos niveles o más es FAIL. Los tests no cuentan.

**No suma nivel** un bucle sobre una colección de tamaño fijo (una lista literal corta) ni sobre `sys.argv`. Cuando se descuenta uno, el reporte lo anota como "Caso excepcional EDA".

**Cómo se arregla:** usá diccionarios o sets para buscar, expresiones regulares, `merge` de pandas o operaciones vectorizadas.

---

### C4 · Sin entrenamiento dentro del Actor

**La idea.** El Actor **usa** un modelo ya entrenado. Entrenar es otro trabajo y va en otra carpeta.

❌ **Mal:**

```python
modelo = RandomForestClassifier()
modelo.fit(X, y)                    # entrena dentro del Actor
```

✅ **Bien:**

```python
modelo = joblib.load(RUTA_MODELO)   # carga un modelo ya entrenado
prediccion = modelo.predict(X)
```

**Qué mide la herramienta (R2):**

- **R2.1** · ❌ `fit`, `partial_fit`, `Trainer`, `backward`, optimizadores, `xgb.train`… dentro del Actor.
- No cuentan las señales débiles (`scaler.fit`, `train_test_split`) ni un `fit` dentro de un archivo de tests.
- 🔎 Un `fit` dentro de un **método llamado `fit`** (el que scikit-learn exige a sus clases): queda en revisión manual. Si nadie lo llama, conviene borrarlo.
- **R2.2** · 🔎 Una función con bucles anidados (`mlLoopDepth`, 2) que usa una librería de entrenamiento (sklearn, torch, tensorflow, xgboost…). pandas y numpy **no** son librerías de entrenamiento.

**Se puede cargar con `joblib.load` o con `pickle.load`: ambos valen.**

**Cómo se arregla:** mové el entrenamiento a `entrenamiento/` (fuera del Actor) y dejá en el Actor solo el archivo `.joblib` o `.pkl` resultante.

---

### C5 · El modelo existe y se puede verificar

**La idea.** Si el Actor carga un modelo, debe poder comprobarse que el archivo está donde dice estar, y el código debe fallar de forma explícita si falta. Un modelo local, anclado a la carpeta del Actor y que viaja dentro de ella, ya cumple esto: `joblib.load` falla solo si el archivo no está.

❌ **Mal:**

```python
modelo = pickle.load(open("modelo.pkl", "rb"))    # ruta suelta, sin comprobar
```

```python
urllib.request.urlretrieve(URL, "modelo.pkl")     # descarga el modelo en cada corrida
```

✅ **Bien:**

```python
RUTA_MODELO = Path(__file__).parent / "modelo.joblib"   # anclada al archivo

def cargar_modelo():
    if not RUTA_MODELO.exists():
        raise FileNotFoundError(f"Falta el modelo en {RUTA_MODELO}")
    return joblib.load(RUTA_MODELO)
```

**Qué mide la herramienta (R3.1 a R3.5):**

| ID | Pregunta | Resultado |
|---|---|---|
| R3.1 | ¿El archivo del literal de la ruta existe en el repo? | ❌ si no existe |
| R3.2 | ¿La ruta está anclada (`__file__`, `BASE_DIR`, `importlib.resources`)? | ✅ anclada · ❌ absoluta o URL · 🔎 relativa, de configuración o dinámica |
| R3.3 | ¿Falla de forma explícita si el archivo falta? | ✅ si se comprueba (`exists`, `is_file`) o se lanza un error, **o si es un archivo local anclado que viaja dentro del Actor** (el propio `joblib.load` falla si no está) · ❌ si descarga o escribe en el mismo lugar · 🔎 si la ruta no es verificable y no se comprueba nada |
| R3.4 | ¿Hay una URL en el ámbito de la carga? | ❌ |
| R3.5 | ¿La función de carga y la extensión son admitidas (`pickle`/`joblib`, `.pkl`/`.pickle`/`.joblib`)? | ❌ si no |

También se entiende esta variante: leer los bytes con `ruta.read_bytes()` y abrirlos con un `pickle.Unpickler` propio (útil cuando el modelo necesita una clase propia para abrirse).

**Si el Actor no carga ningún modelo, C5 es NA** (no resta).

**R3.6:** la coherencia entre el modelo y su entrenamiento no se puede medir desde el código: queda siempre como revisión manual y no cuenta en C5.

**Cómo se arregla:** anclá la ruta con `Path(__file__).parent`, incluí el archivo en el Actor y no descargues el modelo. El `exists()` + `raise` solo hace falta si la ruta no se puede verificar (por ejemplo, el nombre llega por parámetro).

---

### C6 · Sin secretos expuestos

**La idea.** Una clave a la vista, en el código o en un README, es una clave regalada.

❌ **Mal:**

```
https://api.make.com/webhook/abc123realtoken
https://api.apify.com/v2/acts/x/runs?token=apify_api_Zk9...
```

✅ **Bien:**

```
https://api.apify.com/v2/acts/x/runs?token=$APIFY_TOKEN
https://api.apify.com/v2/acts/x/runs?token=<TU_TOKEN>
```

**Qué mide la herramienta:** busca URLs con parámetros `token`, `key`, `secret`… y webhooks de Make. En el reporte, **un valor real se muestra como `***`**. Si hay alguno, C6 queda en 🔎 MANUAL (puede ser un secreto real o no; lo decidís vos).

**Los marcadores se muestran completos y pasan:** `$APIFY_TOKEN`, `${TOKEN}`, `{{token}}`, `%TOKEN%`, `<TU_TOKEN>`, `YOUR_TOKEN`, `xxxx`.

**Cómo se arregla:** usá variables de entorno o los secretos de la plataforma, y poné un marcador en la documentación. Si una clave real ya se publicó, **revocala y generá otra**.

---

### C7 · Los tests prueban código real

**La idea.** Un test que no usa tu código no prueba nada.

❌ **Mal** (solo mocks, no importa nada del proyecto):

```python
def test_algo():
    mock = Mock(return_value=3)
    assert mock() == 3
```

✅ **Bien:**

```python
from src.limpieza import limpiar

def test_limpiar_quita_espacios():
    assert limpiar("  hola ") == "hola"
```

**Qué mide la herramienta:**

- ✅ PASS si hay tests que importan un módulo del proyecto.
- 🔎 MANUAL si hay tests pero ninguno importa código propio.
- ➖ NA si no hay tests (no suma, pero tampoco resta).

**Cómo se arregla:** importá y probá un módulo de `src/`.

---

### C8 · Sin sobreingeniería

**La idea.** Complicar de más también es un defecto: código que nadie usa, clases donde alcanzaba una función, herencias profundas.

**Las 4 señales que busca la herramienta:**

| Señal | Ejemplo |
|---|---|
| **Función sin ningún uso** (código muerto) | `def calcular_extra(): ...` y nadie la llama |
| **Clase sin bases y sin ningún uso** | `class Auxiliar: ...` que nunca se instancia |
| **Clase sin estado con un solo método** | ver abajo |
| **Herencia de tres generaciones o más** | `A → B → C → D` |

❌ **Mal** (una clase sin estado con un solo método):

```python
class Normalizador:
    def normalizar(self, texto):
        return texto.strip().lower()

Normalizador().normalizar(t)
```

✅ **Bien** (alcanza con una función):

```python
def normalizar(texto):
    return texto.strip().lower()
```

✅ **Esto sí está bien** (una clase con estado que se arma una vez y se consulta muchas):

```python
class IndiceBusqueda:
    def __init__(self, marcas):
        self.patron = re.compile("|".join(marcas))   # estado: se arma una vez
    def buscar(self, texto):
        return self.patron.search(texto)
```

**Cuántas señales cuestan qué:**

| Señales encontradas | Resultado | Resta |
|---|---|---|
| 0 | ✅ PASS | nada |
| 1 a 3 | 🔎 MANUAL | medio punto |
| 4 o más | ❌ FAIL | un punto |

**Lo que no se marca** (para no dar falsas alarmas): tests, `scripts/`, `__init__.py`, `__main__.py`; funciones decoradas (rutas, fixtures); los puntos de entrada (`main`, `handler`, y la `pageFunction` de los scrapers de Apify); `export` de JavaScript; y cualquier clase **con base** (puede ser el gancho de un framework o la clase que un modelo guardado necesita para abrirse).

**Cómo se arregla:** borrá lo muerto y cambiá las clases sin estado por funciones.

**Límite conocido:** los usos se cuentan por nombre en todo el proyecto, tests incluidos: una función que solo usa un test no se marca. Todavía no se detectan los métodos muertos ni las funciones que solo reenvían a otra.

---

## 6. Cómo leer el reporte

El reporte tiene secciones en este orden. Para empezar alcanza con las tres primeras.

| Sección | Qué te dice |
|---|---|
| **SUMMARY** | Un resumen de una pantalla: cuántos archivos, qué se encontró, la fila `Grade` |
| **ATTENTION** | Lo que hay que mirar, ordenado: `Defect` (defecto crítico), `Risk` (riesgo), `Suggestion` (a revisar a mano) |
| **GRADE** | El puntaje, los puntos perdidos (`8 − puntaje`) y el estado y el costo (0, 0.5 o 1) de cada criterio C1–C8 |
| **LEVELS** | Niveles cualitativos de datos hardcodeados |
| **CRITERIA** | El detalle de cada subrequisito R1.1 a R4.5, con los umbrales que se usaron |
| **STACK** | Qué herramientas detectó (Streamlit, FastAPI, Make…) y el control de endpoint |
| **FILE INDEX / DETAIL** | Archivo por archivo: imports, clases, funciones, URLs |
| **DATA FLOWS / TREE** | Qué archivo escribe qué, y el árbol de carpetas |
| **LEGEND** | Qué significa cada símbolo |

Los hallazgos vienen con **archivo y línea** (`src/main.py:42`). Sin `-details` no se muestra código: se muestran rangos de líneas. Con `-details` aparecen las porciones de código y los PASS.

---

## 7. Mi puntaje es bajo: ¿qué arreglo primero?

1. **C1 en FAIL**: primero, porque limita el puntaje a 3 aunque lo demás esté perfecto.
2. **Los ❌ FAIL** (restan un punto cada uno), en el orden C2, C3, C4, C5.
3. **Los 🔎 MANUAL** (restan medio punto): decidí en cada uno si es un problema real.

Cada criterio de la [sección 5](#5-los-8-criterios-uno-por-uno) termina con su **Cómo se arregla**. Después de cada arreglo, volvé a correr `patterntree` y mirá cuánto subió el puntaje.

---

## 8. Preguntas frecuentes

**Leo una clave con `actor_input.get("google_maps_api_key")`. ¿Estoy mezclando SDK y cliente?**
No. Leer el input es SDK. El problema es otro: con esa clave el Actor trae datos de Google que **no pasan por la validación del SDK**. Lo cubre C2 (R1.6): FAIL si además se ve la llamada, MANUAL si no.

**El reporte marca algo que para mí es correcto.**
Los MANUAL existen para eso: la herramienta duda y decide una persona. Los FAIL salen con archivo, línea y texto, así que podés verificar el hallazgo.

**¿Se puede cambiar la escala o los umbrales?**
Sí, editando `rules/criteria.json` y recompilando (ver [sección 10](#10-para-quien-mantiene-la-herramienta)).

---

## 9. SDK, ApifyClient y endpoint propio

**El SDK es el endpoint.** Un Actor usa **o bien** el SDK de Apify **o bien** un endpoint propio (FastAPI, Express). No se mezclan.

| Mezcla | Resultado |
|---|---|
| SDK `apify` + `ApifyClient` en el código del Actor | ❌ R1.5 FAIL |
| SDK + endpoint propio (FastAPI, Express) | ❌ control del stack FAIL (roles `platform` y `own-endpoint`) |
| `ApifyClient` + endpoint propio en el Actor | ❌ R1.5 FAIL |
| Solo `ApifyClient`, sin SDK | 🔎 R1.4 MANUAL y sin rol: un script que llama a un Actor no es un Actor |


### El control de endpoint (stack)

La herramienta detecta qué herramientas aparecen en el proyecto (se anota, no puntúa). Lo único con consecuencia es este control: un proyecto con código debe mostrar **un solo rol**.

| Resultado | Cuándo |
|---|---|
| ✅ PASS | Un solo rol: Apify SDK + Dockerfile, o FastAPI/Express + Dockerfile |
| ❌ FAIL | Los dos roles: FastAPI + Apify SDK, Express + Apify SDK |
| ❌ FAIL | Ninguno: un script con `main`, un CLI o una app Flask |

---

## 10. Para quien mantiene la herramienta

### De los criterios a las reglas internas

C1 ← R4 · C2 ← R1 (más datos fijos e intermedios, que solo suman MANUAL) · C4 ← R2 · C5 ← R3.1 a R3.5 (NA si no hay artefacto) · C3, C6, C7 y C8 se miden aparte (`grade.go`, `grade_overeng.go`). Cada criterio toma el peor de sus subrequisitos. R1 y R3 son **críticos**: un FAIL hace FAIL el veredicto del informe (código de salida 2); R2 y R4 solo restan.

Los subrequisitos R2, R3 y R4 están explicados con su ID en C4, C5 y C1. Los de R1:

| ID | Verificación | Estados |
|---|---|---|
| R1.1 | Llamada de red con librería genérica, biblioteca de servicio de afuera (`network.dataSources`) o `pd.read_*` con URL literal | FAIL con llamada · MANUAL si la librería se usa pero no se ve la llamada |
| R1.2 | Import de red sin uso | Indicio; PASS |
| R1.3 | URL literal `http(s)://` dentro de una llamada de red | FAIL |
| R1.4 | Uso del SDK (`apify`). También pasa si el insumo llega por el endpoint propio | PASS · MANUAL si no se encuentra |
| R1.5 | Sin `ApifyClient` dentro del Actor (`Actor.apify_client` es SDK) | PASS · FAIL |
| R1.6 | Una clave que parece credencial en el input (`input.get("google_maps_api_key")`, `input["token"]`, `input.apiKey`). No cuentan el token de Apify ni `max_tokens` | FAIL si hay llamada de afuera · MANUAL si no se ve |

**Umbrales** (`criteria.entryPoint.thresholds` en `rules/criteria.json`): `e5LogicLines` 30, `ownFunctions` 3 y `e4LoopDepth` 1 están a calibrar; `mlLoopDepth` es 2.

**Cómo se detecta el punto de entrada:** rutas (`@app.post`, `app.post('/x', h)`), handlers de nube (`lambda_handler`, `handler`), el bloque `__main__` (si solo llama a una función local, esa es la entrada), comandos CLI, funciones con nombre de handler (`main`, `predict`…) e inicio de servidor. Se evalúan los archivos del mejor tipo encontrado y prevalece el peor resultado. Los archivos de `scripts/`, `notebooks/`, pruebas y tests no son punto de entrada.

**Clases de ruta (R3):** `url` · `anchored` · `config` · `absolute` · `hub` (solo `from_pretrained`) · `relative` · `dynamic`. La ruta se resuelve por las asignaciones del archivo y por el valor por defecto de un parámetro.

**Sin código ejecutable:** R1, R2 y R3 son NA. Solo se analizan Python, JS y TS; los notebooks y binarios no se leen.

### Archivos de reglas (`rules/*.json`)

Se embeben con `go:embed`: **hay que recompilar (`./build.sh`) después de editarlos.**

| Archivo | Qué guarda |
|---|---|
| `rules/criteria.json` | Patrones de R1–R4, umbrales, la escala del puntaje (`criteria.grade`: `scale`, `cap.whenC1Fail`, `criteria`) y la rúbrica en español (`criteria.rubric`) |
| `rules/stack.json` | La tabla de herramientas (38) y la lista `exclusive` de roles de endpoint |

Tabla de reconocimiento del stack: `imports` (módulo importado), `urls` (regex sobre URLs ya extraídas), `files` (nombre base de archivo) y `text` (regex sobre líneas de `.md`, `.sh`, `.yml`, `Dockerfile`, etc.). Agregar una herramienta es agregar una entrada, sin tocar código. El patrón de Make distingue mayúsculas para no confundirlo con `make` de un Makefile.

### Arquitectura

`package main` plano, más `detector/` (clases y funciones) y `rules/` (JSON embebidos).

```
main → analyze ─ scanProject/walk ──(un worker por CPU)── inspectFile ─ verifyAll
                    │                                          │              │
                    │  carpetas: árbol, entornos omitidos      │  un parseo   │  GET por URL
                    │                                          ▼              ▼
                    └──────────────────────────────►  score  →  render  (texto)
```

El prefijo de cada archivo dice su capa:

| Prefijo | Capa | Archivos principales |
|---|---|---|
| `main` | Orquestación | `main.go` |
| `scan_` | Carpetas y archivos | `scan_walk.go`, `scan_file.go` (la tabla `extensions` es la única fuente de verdad de extensiones) |
| `parse_` | Texto a árbol (tree-sitter) | `parse_tree.go`, `parse_docs.go` |
| `code_` | Análisis de código | `code_imports.go`, `code_symbols.go`, `code_components.go`, `code_json.go`, `code_criteria.go` |
| `rules` | Reglas JSON | `rules.go`, `rules_criteria.go`, `rules_stack.go`, `rubric_rules.go` |
| `score_`, `grade` | Puntos, veredictos y puntaje | `score_data.go`, `score_criteria.go`, `score_stack.go`, `unit_scope.go`, `grade_scale.go`, `grade.go`, `grade_overeng.go` |
| `rubric` | CSV de `-rubric` | `rubric.go` |
| `verify_` | Verificación de URLs | `verify_http.go` |
| `report` | Informe | `report*.go` |
| `detector/` | Clases y funciones: herencia, subclases, `UseCount`, `DepthBelow` | `symbols_info.go`, `lang_python.go`, `lang_javascript.go` |

Convenciones: un archivo nuevo toma el prefijo de su capa; se divide solo si pasa de ~450 líneas y mezcla dos responsabilidades; nombres con guion bajo; sin paquetes nuevos más allá de `detector/`.

### Pruebas

```bash
go mod tidy && go vet ./... && go test ./...
```

`grade_scale_test.go` prueba el costo de cada estado, el puntaje (8 menos el costo redondeado hacia arriba), los puntos perdidos, el corte, la validación de las reglas y que `criteria.json` traiga la escala de 0 a 8 con los ocho criterios; `rubric_test.go` comprueba los ocho CSV.

### Límites conocidos

- La complejidad es una estimación heurística sobre los bucles, no un cálculo real de costo.
- Los criterios son heurísticas sobre el nombre de la llamada: un `.fit` de un objeto que no sea modelo ni preprocesador conocido cuenta como entrenamiento. Una librería que no esté en el JSON no se ve.
- El tipo de archivo sale solo de la extensión; no hay detección de binarios.
- El stack se detecta por import, URL, archivo o texto, no por lo que la herramienta hace en el producto. No mira `requirements.txt` ni `package.json`, no detecta flujos de n8n ni blueprints de Make, y Flask, Django, Fastify y Koa no cuentan como endpoint.
- El estado HTTP de las URLs depende de que haya red.
