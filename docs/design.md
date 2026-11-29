# Design

## What exists, and what each gets wrong

| | execution | state between cells | order | speed |
|---|---|---|---|---|
| Jupyter (Python) | interpreter, one process | values, hidden and mutable | whatever order the cells were clicked in | interpreted; numpy in C |
| gophernotes | gomacro interpreter | values | clicked order | interpreted Go; generics partial |
| GoNB | compiles the cell plus the declarations it memorised, then runs it | **declarations only — values are computed again on every run** (it ships a `cache` package as the workaround) | clicked order | native |
| marimo (Python) | interpreter | values | **reactive graph from static analysis**; one definition per name | interpreted |

None has native speed, kept values and a reproducible order together. go-notebook is built to have all three.

## Decisions

### A notebook is a Markdown file

Its ` ```go ` blocks are the cells; everything else is prose, kept byte for byte (`format.Parse(src).String() == src` for every input; it is fuzzed). GitHub and every Markdown viewer show a notebook as a document, and a diff of a notebook is a diff of text. No output is ever written into it.

A valid Go file was considered first and rejected. Go allows no statements at the top level, and `x := load(path)` or `fmt.Println(x)` at the top level of a cell is most of what a notebook is. Wrapping every cell in a function costs the user more than editor support on the raw file gains. The kernel produces the valid Go program instead; see below.

### A cell is Go with top-level statements

```go
import "math"
func sq(x float64) float64 { return x * x }
y := sq(math.Pi)
y
```

Top-level `func`, `type` and `import` are declarations of the notebook. The rest is the cell's statements, run in order. The names a cell defines at the top level (`:=`, `var`, `const`, `func`, `type`) are notebook variables, readable from every cell. A final expression is the cell's display value. A call returning `(value, error)` shows the value, and a non-nil error fails the cell, so its readers do not run on a value that is not there. Other calls with several results, and `(int, error)` — the byte counts of `fmt.Println` and `Write` —, are run for their effect and not shown.

Three rules make the order a function of the code, as in marimo:

- **One definition per name.** Go already forbids two package-level declarations of a name, which gives this rule for free.
- **No assignment to another cell's variable.** The dependency graph would not see the change. Mutation through a method or an element cannot be seen statically and is not refused (marimo makes the same choice).
- **Private names stay in their cell**: a name starting with `_`, and `err`, which nearly every cell declares and none means to share.

### Dependencies come from syntax; types come from go/types

`analysis` finds each cell's definitions and free identifiers from the parse alone, so it works on code that does not compile yet. Those give the graph, its order and its errors (cycles, double definitions, foreign assignments).

`gen` writes the program. Each cell becomes a function. Its variables become package-level variables, which needs their types: `gen` type-checks the cells one by one in dependency order to learn them. The cells' text is kept as it is and edited in place: `:=` becomes `= `, `var x T` becomes `x = *new(T)` so that running the cell again resets it, constants move to package level, and the display value is wrapped in `_k.Show(...)`. `/*line nb.md:L:C*/` directives point every line back into the notebook, so compiler errors and panic stacks name the notebook's own lines.

A variable whose type cannot be written outside its package (an unexported type) cannot be shared. The error says so and suggests a private name.

### Native code, kept values

The kernel compiles the program into a worker process. Go's build cache makes rebuilding after a one-cell edit cost about a tenth of a second here. The kernel then does the least work that brings the results up to date:

- **A cell's key** is a hash of its source, the import paths of the packages it refers to, the Go toolchain's version, the work module's `go.sum` when the cell uses a package outside the standard library, and the keys of the cells it reads. Its position is not part of it, so moving cells runs nothing; neither does an import another cell adds. Upgrading Go, or a dependency, runs again what it could change.
- **An unchanged key keeps its result.** After a rebuild, the variables the cell made are handed to the new worker, not computed again.
- **Values are encoded** with their own `MarshalBinary` when they have one, and with gob when every field they can hold is exported (gob would silently drop the others). Anything else is **volatile**: its cell runs again, but only when a cell that reads it has to run.
- **Results and values are kept on disk** in the work directory, so a new kernel, or the next `notebook run`, starts where the last one stopped.
- **A failing cell stops its readers**, which report why. A worker that dies (`os.Exit`, a crash outside the recovered call) is restarted on the next run.

This assumes a cell computes the same values from the same inputs. A cell that reads the clock or an unseeded generator should be run explicitly (`Kernel.RunCell`).

### Ruby cells

A ` ```ruby ` block is a Ruby cell. The Ruby is [go-embedded-ruby/ruby](https://github.com/go-embedded-ruby/ruby) ("rbgo"), a bytecode VM written in Go, with the [go-scikit bindings](https://github.com/go-scikit/ruby) registered: `Stats`, `Special`, `Optimize`, `Integrate`, `DataFrame`, `Plot` over the same Go libraries a Go cell imports, and rbgo's own `NDArray`. A notebook with Ruby cells adds `github.com/go-scikit/ruby` to the work module, and the worker is built with `-tags rbgo_core` (the Ruby language and its numeric stack, no gems). The worker holds one interpreter, so the Ruby cells share one top-level binding.

- **Names.** `analysis` reads a Ruby cell with rbgo's own parser, [go-ruby-parser](https://github.com/go-ruby-parser/parser). The cell defines the locals it assigns at its top level, and the methods, constants, classes and modules it defines there. It uses the names it reads before assigning them: a local, a method called without a receiver, a constant. The rules of Go cells apply too: one definition per name, no assignment to another cell's variable, and `_x` stays in its cell.
- **Across languages only variables are shared.** A Go cell sees a Ruby cell's top-level locals, but not its methods, constants or classes. It does not see a local named like a Go keyword or predeclared identifier either (`len`, `type`, `int`): that local stays Ruby's. A Ruby cell sees a Go cell's variables, but not its funcs or types. A Go variable whose name starts with an upper-case letter is a Ruby constant there.
- **Go to Ruby**: before a Ruby cell runs, each Go variable it reads is set as a Ruby local, converted by rbgo:
  - numbers, strings and booleans as such;
  - slices as Arrays, maps as Hashes;
  - an `*ndarray.Array` as the NDArray itself, not a copy;
  - any other value (a `*plot.Figure`, a struct) as an object that comes back to Go as itself.
- **Ruby to Go**: after a Ruby cell runs, each local it assigns is stored in a Go variable whose type is the type of its value ([cells.GoValue](https://github.com/go-scikit/ruby/tree/main/cells)):

  | Ruby value | Go type |
  | --- | --- |
  | nil | `any` (nil) |
  | true, false | `bool` |
  | Integer | `int64` (`*big.Int` when it does not fit) |
  | Float | `float64` |
  | String | `string` |
  | Symbol | `ruby.Symbol` |
  | Complex | `complex128` |
  | Rational | `*big.Rat` |
  | NDArray | `*ndarray.Array`, the same array |
  | Array of all Floats, all Integers, all Strings, all booleans | `[]float64`, `[]int64`, `[]string`, `[]bool` |
  | any other Array | `[]any` |
  | Hash with String keys | `map[string]any` |
  | Hash with Symbol keys | `map[ruby.Symbol]any` |
  | any other Hash | `map[any]any` |
  | a go-scikit object | the Go value it wraps: `*plot.Figure`, `stats.TTestResult`, `*optimize.Result`, … |
  | any other Ruby object | `ruby.Value` (go-embedded-ruby), which a Go cell can `Call` |
- **The type comes from the value, so it is known once the cell has run.** The worker reports the type of each variable a Ruby cell assigns, and the kernel keeps these types in the work directory. A Go cell that reads a Ruby variable of a type not known yet is deferred, together with whatever reads it: the program is built without it, the Ruby cell runs, and the deferred cells are compiled with the type and run, all in the same `Run`. A later change of type does the same for the Go cells that read the variable. A variable that is nil, or has no nameable Go type, is an `any`.
- **Keys and keeping**: a Ruby cell's key is its source and the keys of the cells it reads, plus `go.sum`, which pins rbgo and the bindings. Ruby locals are kept like Go variables, through their Go holders: a new worker sets them back into its interpreter before the first cell that reads them. A cell that defines methods or constants is volatile, because they live only in the interpreter: a new worker runs it again before a cell that needs them.
- **Display and errors**: a cell that ends in an expression shows its value. A figure shows itself (SVG), and anything else shows its `inspect`, so an NDArray appears in NumPy's form. An exception fails the cell with `file:line: message (Class)` at the notebook's line, and the backtrace frames in the notebook.

### R cells

A ` ```r ` block is an R cell. The R is [go-embedded-r/r](https://github.com/go-embedded-r/r) (v0.13.1; the `Options` limit semantics are unchanged since v0.4.0, and v0.13.0 added the file options: rcells sets `MaxFileBytes` to 64 MiB and leaves `FileRoot` empty and `Env` nil, so a cell's files are a private in-memory tree and no host file or variable is reachable, `TestFilesAreSealedFromTheHost`), a pure-Go R: its parser for the names and the syntax errors, its `eval` package for the running. A notebook with R cells makes the worker import `github.com/go-notebook/notebook/rcells`, which owns one `eval.Session` for the notebook, so the R cells share one global environment as the Ruby cells share one interpreter. Nothing else imports the evaluator (`analysis.TestNoEvaluatorImport`): the WebAssembly cores and the command do not carry it.

- **Names stay in R.** `analysis` reads a cell as before, so R cells are ordered by what they assign and read. The variables are not shared with the other languages, either way (`analysis.Isolated`): there is no conversion of an R vector to a Go value or back yet, and a Go or Ruby cell that reads an R name does not see it (it is undefined there), as an R cell does not see a Go variable. This is the one rule R does not have in common with Ruby, and the next thing to design.
- **Keeping.** An R cell's key is its source and the keys of the R cells it reads, plus `go.sum`. Its variables live in the session, which a new worker lacks, so each R cell declares a volatile marker: after a rebuild, the R cells a stale cell reads run again, in the new session, before it.
- **Output.** What the cell prints (`print`, `cat`, the auto-printed value of every visible top-level expression, as an R console shows it) is its standard output; an invisible value, `x <- 1` or `invisible(x)`, prints nothing. `message()` output goes to the standard error, with the warnings the cell raised in R's own form (`Warning message:` and `In f(x) : text`, or `Warning messages:` and a numbered line each). An error fails the cell as `Error in f(x) : text` (`Error: text` with no call), after the output it had written, and with the warnings raised before it under `In addition:`, as R prints them. R's wrapping of a long message onto a second line is not reproduced.
- **Limits.** since v0.4.0 go-embedded-r bounds every evaluation by default (a zero option is its default: 30 million steps, 16 GiB, 10 s, depth 5000 (300 under wasm since v0.17.1, and it also bounds the native walkers: identical, print, deparse, unlist), R's `expressions`, vectors of 2^28), and `eval.Unbounded` is the only way to remove a bound. An R cell can still loop without end (`while(TRUE) 0`), allocate without end (`for (i in 1:1e9) numeric(1e7)`) or recurse without end, so the worker gives its session tighter bounds of its own, from `kernel.Options.R` (`runtime.RLimits`: zero is the notebook default below, `-1` (`runtime.Unbounded`, `eval.Unbounded`) is no bound, at every layer down to `NOTEBOOK_R_LIMITS`). Steps count calls and loop iterations, and the allocation counts copies:

  | Limit | Default | Why |
  | --- | --- | --- |
  | `MaxAlloc` | 512 MiB | the bytes of vectors one cell allocates **in total**, garbage included: growing a vector with `c(x, i)` allocates n²/2 elements to hold n, which is what the bound catches. It is the heap one cell may fill, and a cell that needs more says so |
  | `MaxSteps` | 50 million steps | a bound that does not depend on the machine. A step is a call or a loop iteration (go-embedded-r v0.4.0): `for (i in 1:n) s <- s + i` costs 3 an iteration and the same in a `while` with its test 4 (measured: the limit ends them at 16,666,666 and 12,499,999 iterations), so 50 million steps are 12.5 to 16.6 million iterations: a simulation of that size runs, and an endless loop ends in seconds (a few, on a machine at load 30) |
  | `Timeout` | 30 s | what a person waits for a cell. It is also the only bound on a loop that catches the step limit's own error (`repeat tryCatch(…, error = function(e) NULL)`), which R code can |

  `MaxVector` is set to 2^26 elements (512 MiB of doubles, the same as `MaxAlloc`), `MaxDepth` stays R's 5000, and the cell's own source is bounded as `analysis` bounds it (4 MiB, depth 1000). Each limit ends the cell with R's own error (`Error: evaluation step limit reached`, `Error: memory limit exceeded: more than 536870912 bytes of vectors allocated`, `Error: evaluation nested too deeply: infinite recursion / options(expressions=)?`, `Error in numeric(2^27) : cannot allocate vector of length 134217728`), or, for the time, with `stopped: the R cell ran longer than 30s, the limit`; the session and its variables are kept. `--timeout` and `--memory` still apply to R cells: they kill the worker, and with it the session. The kernel hands the limits to the worker in `NOTEBOOK_R_LIMITS`; a worker started without it gets the defaults, never no limits. `rcells.TestLimits` and `rcells.TestAllocBomb` check each one, and CI runs them by themselves under `GOMEMLIMIT` and `ulimit -v`; the bomb test also asserts that the heap stayed under the limit plus 256 MiB.
- **Not done.** Values do not cross to Go or Ruby, and an R cell shows text only (its printed output), no figure.

### Julia cells

A ` ```julia ` block is a Julia cell, over [go-embedded-julia/julia](https://github.com/go-embedded-julia/julia): `syntax` and `expr` for the names and the syntax errors (analysis, through `analysis/parsers`), `interp.Kernel` for the running (worker, through `jcells`, linked by `analysis.Runtime`). The shape is R's, with these differences.

- **The image, pinned.** The kernel boots from a prebuilt Base image that the module does not contain. `jcells.Version` (`v0.28.0`) and `jcells.Digest` (its SHA-256 `ed356224…d042d`, for 25,819,568 bytes, from that release's notes and `.sha256` asset) are pinned as go.sum pins a module: `interp.FetchKernel` hashes the download and the cached copy and loads nothing else, because an image carries no signature and a load writes state the whole process shares. The fetch happens on the first Julia cell a worker runs (`jcells.New` does not touch the network); the cache is `os.UserCacheDir()/go-embedded-julia/images`. The fetch is bounded to five minutes (the generated program's context has no deadline) and tried once: a kernel that cannot start fails that cell and every later Julia cell of the session, at once, with the same text. `TestImageIsPinned` checks what a session asks the fetcher for, and that it asks once, with no network; `TestAWrongImageIsNeverLoaded` puts wrong bytes at the cache file's real name (`<version>-<first 8 bytes of the digest>.img`) and checks that they are removed and never loaded (mutation-checked: with the fetcher's hash test removed it fails).
- **One kernel, one Main.** A session holds one kernel, and a kernel runs one cell at a time, so `Eval` is serialised. The globals, functions and structs of a cell are in Main for the next. The value of the last expression is the kernel's `text/plain` display, shown unless it is `nothing` or the cell ends in a semicolon; an exception is `ERROR:` and julia's `showerror` text, after the output the cell wrote before it.
- **Limits.** `runtime.RLimits` as for R: the timeout and the step count (statements) pass as they are, `MaxAlloc` in bytes becomes the kernel's element budget at 16 bytes per element (a Go `any`; at least one element), and the output is cut at 16 MiB per stream with a notice. The memory budget is a floor of the heap, not a bound on it: it counts the elements of the memories (arrays, dictionary tables) a cell allocates in total, garbage included, a boxed value costs more than 16 bytes, strings and big integers are not counted, and one memory may not have more than 2^24 elements (`VM.MaxMemoryElems`) whatever the budget, so `Array{Float64}(undef, 2^25)` fails even with no budget. The error is the kernel's own text. The kernel interrupts the cell at the deadline or when the context is done, so a loop that never ends stops; but the generated program calls `Run` with no context, so what ends a cell there is the time limit and the worker's `--timeout`, and the context is for an embedder of `Eval`. `TestTimeout`, `TestStepLimit`, `TestMemoryLimit`, `TestOneArrayIsCapped`, `TestAllocBomb` (the memory-limit error specifically, and the heap staying under the budget plus 512 MiB) and `TestCancel` check each one, and CI runs the bombs by themselves under `GOMEMLIMIT` and `ulimit -v`. The tests that need the image skip when the machine is offline, and fail when `CI` is set: a lane that ran no cell is not green.
- **Variables cross, as Ruby's do.** Since go-embedded-julia v0.17.0 the kernel has `Get(name)` and `Set(name, v)` (#60), so Julia is not `Isolated`: its variables cross to the other languages, its functions, macros, constants and types do not (`analysis.localsLang`, the rule of Ruby's), and it learns the Go types of its variables (`TypeLearner`). The table is the kernel's: Int64, Float64, Bool, String, Vector{Float64} and Vector{Int64}, and Matrix{Float64} and Matrix{Int64} as `interp.Matrix[T]` (column-major), copied both ways. `gen/julia.go` follows `gen/ruby.go`: a cell declares its variables with the type the last run noted (`Options.RubyTypes`, shared by name), `Run` takes `In` and `Out` variables and a `Note` that records each Out variable's Go type (`jcells.GoType`, in the notes' syntax: `{github.com/go-embedded-julia/julia/interp}.Matrix[float64]` for a matrix), and a Go cell that reads a variable whose type is not known yet waits for it. A Julia cell's own variables are given from their Go holders only when the kernel lacks them (`IfAbsent`: a new worker, whose kernel is empty); another language's always. A cell also declares a volatile marker, so a new worker runs it again. A variable of a type that does not cross is noted as `!` and its Julia type (`jcells.Unsupported`, `gen.UnsupportedPrefix`): its holder stays empty, Julia cells read it from the kernel, and a Go cell that reads it is deferred with *it reads d, a Julia variable of type Dict{Int64, Int64}, which does not cross to Go*. A Go value of a type the table does not take fails the Julia cell that reads it with a message that names the type, never a panic. `Set` is not charged to the cell's budget by the kernel, and since v0.18.0 it checks one array's size against `VM.MaxMemoryElems` before it converts (it copied a slice to a `[]any` first in v0.17.0). That is the per-array half of `jcells.give`'s check only: the other half, the total elements of a cell's inputs within `MaxAlloc`, is not upstream's, so `give` still measures first, both halves, and keeps its own message (`TestInputArraysAreBounded`, and `TestOneInputArrayOverTheCapIsRefusedWithoutCopying`, which bounds the refusal's allocation and fails, mutation-checked, without the check). A `[]int` is widened to `[]int64`. Presence in Main (for `IfAbsent`) is `Kernel.Has` (v0.18.0, no copy): the session no longer keeps a record of the names it put there, so a variable that never came through an `Out` list is known too (`TestIfAbsent`). Floats, strings and empty arrays cross exactly (`TestFloatsCrossBitForBit`, `TestInvalidUTF8Crosses`, `TestEmptyArraysCross`, a 3 by 0 matrix included since #76). `TestVariablesCross`, `TestCrossingCopies`, `TestUnsupportedTypeStaysInJulia`, `TestGoValueJuliaCannotTake`, `TestIfAbsent`, `TestVariableChangesType` check it in `jcells`, `TestGenerateJulia` and `TestGenerateJuliaUnsupported` in `gen`, and `kernel.TestJuliaCells` and `TestJuliaErrorsAndTypesThatDoNotCross` through the registry, with a real worker.
- **Not done.** `jcells` does not call `Kernel.Reset` (v0.19.0; v0.20.0 stops a cell's tasks and timers before the rollback, [#104](https://github.com/go-embedded-julia/julia/issues/104); [#93](https://github.com/go-embedded-julia/julia/issues/93)): a worker owns one kernel for its life and `notebook` has no path that runs the cells again from scratch in a live worker (a changed program starts a new worker), so a Reset would have no caller. A cell shows text only; other types do not cross (Dict, structs, Vector of String, Complex...); a process loads one image release ([#49](https://github.com/go-embedded-julia/julia/issues/49)), and since v0.18.0 a refused load changes nothing shared; the Float64 matrix-vector product (go-blas, [#67](https://github.com/go-embedded-julia/julia/issues/67), first part) and non-ASCII case conversion and normalization (utf8proc, [#65](https://github.com/go-embedded-julia/julia/issues/65)) work, pinned the other way by `TestWhatTheImageLackedWorks`; since v0.22.0 level-3 BLAS (trsm, trmm, syrk, symm) is forwarded to go-blas v0.3.0 ([#113](https://github.com/go-embedded-julia/julia/issues/113)), so `A * B`, a triangular product and `A' * A` work (`TestMatrixProductsWork`, which fails on v0.20.0 with *not ported yet: ccall dtrmm*, and on v0.22.0 under the default limits, whose first product ran more than 50 million statements; v0.24.0's image carries that inference, [#119](https://github.com/go-embedded-julia/julia/issues/119)), and v0.21.0 made a Float64 Memory a typed `[]float64` ([#112](https://github.com/go-embedded-julia/julia/issues/112)); since v0.25.0 LAPACK's LU and Cholesky (getrf, getrs, potrf, potrs; go-blas v0.4.0, [#127](https://github.com/go-embedded-julia/julia/pull/127)) work, so `A \ b`, `lu` and `cholesky` run and a singular matrix raises SingularException (`TestLinearSolveAndCholeskyWork`: residual and factor judged against values computed in the test, default limits); since v0.26.0 a `@generated` function's body runs ([#128](https://github.com/go-embedded-julia/julia/pull/128)) and SHA-1/256/512 give the FIPS 180-4 digests (`TestGeneratedFunctionsAndSHADigestsWork`, the standard's vectors for "abc", default limits); `UpperTriangular(A) \ B` needs `trtrs`, still upstream's; the playground's WebAssembly core does not link `jcells`. Fixed by v0.17.0 and pinned the other way (`TestSoftScope`, `TestMethodErrorText`): the soft scope of a top-level loop ([#54](https://github.com/go-embedded-julia/julia/issues/54)) and the text of a MethodError ([#55](https://github.com/go-embedded-julia/julia/issues/55)).

### Fortran cells

A ` ```fortran ` block is a Fortran cell, over [go-embedded-fortran/fortran](https://github.com/go-embedded-fortran/fortran): `sema.Session` for the names and the errors (analysis, through `analysis/parsers`), `eval.Session` for the running (worker, through `fcells`). The shape is R's, with these differences.

- **One session, in step with the analysis.** Both sessions see the notebook's Fortran cells in order, the analysis for the graph, `fcells` for the values. A cell is split into program units, the session module `__cell<N>` (the top-level declarations and the procedures) and a run subroutine (the top-level statements); every earlier module is an implicit `use`. Redefinition shadows. A cell the analysis refuses is not run; a cell the evaluator refuses (it supports a subset, and names what it does not) fails with its position and changes nothing. The kernel runs a stale cell again in the live session when only it changed: a new version of what it defines shadows the old one.
- **Isolated, and why.** The values table (`integer(k)` to `int8..int64`, `real(4|8)` to `float32|float64`, arrays to `*ndarray.Array` with 1-based bounds recorded, bib/fortran.md §7) is `sema.GoType`, and `eval.Session.Get` reads scalars, but there is no path that carries an array out of the evaluator's storage, and none that puts a Go value into a cell. Declaring that variables cross would make a Go cell compile against a type whose value it cannot read, so Fortran is `Isolated` like R, and this section is where it changes when the crossing exists. The cost is that a Fortran result reaches the reader only as printed text.
- **Limits.** The evaluator counts steps (DO iterations and procedure calls) against `fcells.Options.MaxSteps` (2^32) and looks at the context every 2^16 of them, so the 30 s time limit (`Options.Timeout`) and the kernel's timeout also end a loop that never reaches the step bound; the count, not a timer, is what ends a loop in WebAssembly. The evaluator's `MaxArrayElems` (2^28), `MaxStringLen` (2^26) and `MaxCallDepth` (2^15) apply per cell; `MaxCallDepth` is a weight under `js` and `wasip1` (go-embedded-fortran v0.24.0: a call weighs the nesting of its statements, bounded by 1500, because a browser's stack overflows at 150 to 2500 nested calls by that nesting); output is cut at 16 MiB in all (one cap for standard output and standard error), and `Options.MaxAlloc` (default 512 MiB, R's) is a counted budget of the storage the session holds: every variable, array, derived-type object and character component is charged before it is allocated and credited when let go, so many small objects are refused like one big array, the temporaries of one statement are summed, a copy is charged to the owner of its destination, and an output statement builds no more values than the output cap could print (`TestAllocBombIsRefused`: accumulation, an array component, a character component). `fcells.TestLimits` and `TestAllocBomb` check them, and CI runs them by themselves under `GOMEMLIMIT` and `ulimit -v`. The kernel does not hand Fortran limits to the worker as it does R's (`NOTEBOOK_R_LIMITS`): they are `fcells`'s defaults.
- **Not done.** Values do not cross; a Fortran cell shows text only; `error stop` ends the cell as `stop` does (its text is on standard error, and the cell does not fail); in the playground, `fcells` is linked into the second WebAssembly core only (with the parsers and R's evaluator), through `Session.Eval`, with the page's own tighter options (200 million steps, 10 s, 512 MiB); the default core stays Go-only.

### What a cell can do, and what stops it

A notebook is a program, and it runs with your rights. A Go cell can reach the files, the network and other processes; so can a Ruby cell, through Ruby's `File`, `IO`, `Dir`, `Process` and `ENV`, and through the bindings that write files (`DataFrame#write_csv`, `Plot::Figure#save_svg`). rbgo's `rbgo_core` build, which the worker uses, leaves out the network libraries (`socket`, `net/*`, `openssl`), and requiring one raises `LoadError`. Run only notebooks you trust, as you would run only programs you trust. `notebook serve` lets a page edit the notebook, which is running code, so it takes the guards described under "Editing in the browser".

Every cell runs in the worker, a process of its own. Whatever a cell does, the kernel survives it:
- **Too long.** `--timeout` (`Options.CellTimeout`) bounds a cell. An endless loop, in Go or in Ruby, has its worker killed, and the cell fails with "stopped: the cell ran longer than …". The next run starts a new worker.
- **Runaway recursion.** In Ruby it raises `SystemStackError`, shown with twelve frames rather than thousands.
- **Too much memory.** `--memory` (`Options.CellMemory`) bounds the heap a worker's cells hold. The garbage collector keeps under it as long as it can; a cell that holds more has its worker stopped and fails with "stopped: the cell went over its memory limit". A single impossible allocation in Ruby (`'x' * 2**62`) raises `NoMemoryError` before that.
- **Ending its own process.** `exit` in Ruby is a `SystemExit` that fails the cell, and the worker lives on. `exit!` is the same. `Process.kill(:KILL, Process.pid)` (not on Windows, where rbgo has no `Process.kill`) and `os.Exit` stop the worker; the cell says so, and the next run restarts it.
- **Panics.** A Go panic fails its cell. A panic of the Ruby parser is the cell's error, not a crash of the notebook (go-ruby-parser#54).

These are tested (`kernel.TestRubyChaos`). The memory limit counts the Go heap; memory a cell holds outside it (a large stack, a mapped file) is bounded only by the operating system.

### Output capture

What a cell prints, through `os.Stdout`, the `println` builtin or C code, is captured by pointing file descriptors 1 and 2 at a pipe for the duration of the cell. The protocol replies travel on a duplicate of the original standard output, so a cell can never forge one. Systems without `dup2` (Windows, js, wasip1) swap `os.Stdout` and `os.Stderr` instead, and do not capture `println`.

### Math in prose

`$...$` and `$$...$$` in prose are typeset by [go-tex/math](https://github.com/go-tex/math) into SVG glyph outlines: TeX's layout from the OpenType MATH table (STIX Two Math), with no MathJax, no script and no network, so the exported page stays static. An inline formula sits on the text's baseline (go-tex returns its depth). Dollar signs follow pandoc's rule, so "costs $20 and $30" stays text. A formula go-tex cannot typeset is shown as its source, marked, with the reason as a tooltip.

### Editing in the browser

`notebook serve` shows the notebook and lets the page change it: double-click a cell (or its edit button) to edit it, Ctrl/⌘+Enter to save, Escape to cancel, and buttons to add a code or text cell or delete one. Each edit rewrites the Markdown file — through `format`, so everything else stays byte for byte — and the watch loop runs what changed, as for an edit made in any other editor. The file stays the only source of truth.

Writing the notebook is running code, so the edit endpoints take two guards. Every change carries the session's random token in a header: only the page served here knows it, and another site can neither read it nor send a custom header without a CORS preflight this server never grants. And the Host must be a loopback name, which defeats DNS rebinding.

### Display

`runtime.Displayer` is a MIME bundle: `Display() map[string][]byte` with `text/plain`, `text/html`, `image/svg+xml`, `image/png`... Values without one show their `%v`.

## Not yet

- A Jupyter wire-protocol front end (JupyterLab, VS Code), and a go-widgets native and wasm UI.
- Running independent branches of the graph concurrently.
- `MarshalBinary` on go-ndarray arrays, so that arrays are kept rather than volatile.
- Ruby cells in a Jupyter front end; a Ruby cell cannot call a Go func of the notebook (funcs are not values Ruby can see).
