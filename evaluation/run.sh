#!/usr/bin/env bash
# Runs every compared tool on the OWASP Benchmark for Python, scores them
# with the official OWASP scorecard generator and writes the tables to
# evaluation/results/owasp-python. See README.md for the protocol.
#
# Needs: git, Python 3.10+, Java 11+ and Maven (for the official scorer),
# Rust and Go (to build USIE), network access to fetch the benchmarks, the
# tools and Semgrep's registry rules.
#
#   SEMGREP_APPENDIX=0 evaluation/run.sh   # skip the other Semgrep rulesets
#   QUICK=1 evaluation/run.sh              # rerun USIE only, reuse the other tools' results
set -euo pipefail
EVAL=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$EVAL/.." && pwd)
W=$EVAL/.work
OUT=$EVAL/results/owasp-python
SEMGREP_RULESET=default
# USIE before the data-flow work (the first commit whose rules carry CWEs),
# built from its source for the ablation.
BASELINE_COMMIT=a1bd0f9911b986fe29a87bd485eb2a70d4ceb8cb
SEMGREP_APPENDIX_RULESETS="default python security-audit owasp-top-ten flask"

"$EVAL/fetch.sh"
BENCH=$W/BenchmarkPython

# ---- tools -------------------------------------------------------------------
if [ ! -x "$W/venv-tools/bin/bandit" ] || [ ! -x "$W/venv-tools/bin/semgrep" ]; then
  python3 -m venv "$W/venv-tools"
  "$W/venv-tools/bin/pip" install -q -r "$EVAL/tools.txt"
fi
BANDIT_VERSION=$("$W/venv-tools/bin/python" -c 'import importlib.metadata as m; print(m.version("bandit"))')
SEMGREP_VERSION=$("$W/venv-tools/bin/semgrep" --version 2>/dev/null | tail -1)
grep -q "bandit\[sarif\]==$BANDIT_VERSION" "$EVAL/tools.txt" || { echo "bandit $BANDIT_VERSION does not match tools.txt"; exit 1; }
grep -q "semgrep==$SEMGREP_VERSION" "$EVAL/tools.txt" || { echo "semgrep $SEMGREP_VERSION does not match tools.txt"; exit 1; }

echo "building USIE"
(cd "$ROOT/engines" && cargo build -q --release --locked -p usie-engine)
(cd "$ROOT" && go build -o "$W/bin/" ./services/scanner/cmd/usie)
cp "$ROOT/engines/target/release/usie-engine" "$W/bin/usie-engine"
USIE_VERSION=$("$W/bin/usie-engine" --version | awk '{print $2}')

if [ ! -x "$W/baseline-bin/usie" ] || [ "$(cat "$W/baseline-bin/COMMIT" 2>/dev/null)" != "$BASELINE_COMMIT" ]; then
  echo "building USIE at $BASELINE_COMMIT (baseline)"
  mkdir -p "$W/baseline-src" "$W/baseline-bin"
  git -C "$ROOT" archive "$BASELINE_COMMIT" | tar -x -C "$W/baseline-src"
  (cd "$W/baseline-src/engines" && CARGO_TARGET_DIR="$W/baseline-target" cargo build -q --release --locked -p usie-engine)
  (cd "$W/baseline-src" && go build -o "$W/baseline-bin/" ./services/scanner/cmd/usie)
  cp "$W/baseline-target/release/usie-engine" "$W/baseline-bin/usie-engine"
  echo "$BASELINE_COMMIT" > "$W/baseline-bin/COMMIT"
fi

"$EVAL/owasp/install-scorer.sh" >/dev/null

# Semgrep registry rules change over time: the snapshot used is kept in .work
# and its hash recorded with the results.
semgrep_rules() {
  local f=$W/semgrep-p-$1.yaml
  [ -s "$f" ] || curl -sSfL -o "$f" "https://semgrep.dev/c/p/$1"
  echo "$f"
}

# The JVM in some environments announces JAVA_TOOL_OPTIONS on stderr.
mvn_quiet() { mvn -q -B -Djava.awt.headless=true "$@" > /dev/null 2> >(grep -v '^Picked up JAVA_TOOL_OPTIONS' >&2); }

# ---- runs --------------------------------------------------------------------
RUN=$W/owasp
mkdir -p "$RUN/results"
cp "$EVAL/owasp/scoringconfig.yaml" "$RUN/scoringconfig.yaml"
declare -A TIMES

timed() { # name command...
  local name=$1; shift
  local start end
  start=$(date +%s.%N)
  "$@" || true # the tools exit non-zero when they report findings
  end=$(date +%s.%N)
  TIMES[$name]=$(python3 -c "print(round($end - $start, 2))")
  echo "  $name: ${TIMES[$name]} s"
}

# rename_tool FILE NAME: give a SARIF run a distinct tool name, so the scorer
# keeps the two USIE configurations apart.
rename_tool() {
  python3 - "$1" "$2" <<'PY'
import json, sys
path, name = sys.argv[1], sys.argv[2]
log = json.load(open(path))
log["runs"][0]["tool"]["driver"]["name"] = name
json.dump(log, open(path, "w"))
PY
}

echo "running the tools on $(basename "$BENCH")"
cd "$BENCH"
if [ "${QUICK:-0}" = 1 ] && [ -s "$RUN/results/Bandit.sarif" ] && [ -s "$RUN/results/Semgrep.sarif" ] && [ -s "$RUN/times-others.env" ]; then
  # shellcheck disable=SC1091
  source "$RUN/times-others.env"
  TIMES[Bandit]=$BANDIT_TIME; TIMES[Semgrep]=$SEMGREP_TIME
  echo "  reusing the Bandit and Semgrep results (QUICK=1)"
else
timed Bandit "$W/venv-tools/bin/bandit" -q -x ./venv -f sarif -r . -o "$RUN/results/Bandit.sarif"
timed Semgrep "$W/venv-tools/bin/semgrep" scan --config "$(semgrep_rules $SEMGREP_RULESET)" --metrics=off --quiet --sarif -o "$RUN/results/Semgrep.sarif" .
printf 'BANDIT_TIME=%s\nSEMGREP_TIME=%s\n' "${TIMES[Bandit]}" "${TIMES[Semgrep]}" > "$RUN/times-others.env"
fi
timed USIE_baseline "$W/baseline-bin/usie" scan . --offline --fail-on none --format sarif --output "$RUN/results/USIE-baseline.sarif" 2> "$RUN/usie-baseline.log"
rename_tool "$RUN/results/USIE-baseline.sarif" "USIE baseline"
timed USIE_syntactic "$W/bin/usie" scan . --offline --no-dataflow --fail-on none --format sarif --output "$RUN/results/USIE-syntactic.sarif" 2> "$RUN/usie-syntactic.log"
rename_tool "$RUN/results/USIE-syntactic.sarif" "USIE syntactic"
timed USIE_dataflow "$W/bin/usie" scan . --offline --fail-on none --format sarif --output "$RUN/results/USIE-dataflow.sarif" 2> "$RUN/usie-dataflow.log"
rename_tool "$RUN/results/USIE-dataflow.sarif" "USIE dataflow"

echo "scoring with the official OWASP scorecard generator"
(cd "$RUN" && mvn_quiet org.owasp:benchmarkutils-maven-plugin:create-scorecard -DconfigFile=scoringconfig.yaml)

# ---- Semgrep rulesets (appendix) ---------------------------------------------
EXTRA=()
if [ "${SEMGREP_APPENDIX:-1}" = 1 ] && [ "${QUICK:-0}" != 1 ]; then
  echo "scoring Semgrep with each registry ruleset"
  for rs in $SEMGREP_APPENDIX_RULESETS; do
    d=$W/semgrep-$rs
    mkdir -p "$d/results"
    cp "$EVAL/owasp/scoringconfig.yaml" "$d/scoringconfig.yaml"
    rules=$(semgrep_rules "$rs")
    "$W/venv-tools/bin/semgrep" scan --config "$rules" --metrics=off --quiet --sarif -o "$d/results/Semgrep.sarif" . || true
    (cd "$d" && mvn_quiet org.owasp:benchmarkutils-maven-plugin:create-scorecard -DconfigFile=scoringconfig.yaml)
  done
fi
# The appendix uses the latest scorecard of each ruleset (QUICK=1 reuses them).
for rs in $SEMGREP_APPENDIX_RULESETS; do
  card=$(ls "$W/semgrep-$rs"/scorecard/Benchmark_*_Scorecard_for_Semgrep*.csv 2>/dev/null | head -1)
  if [ -n "$card" ] && [ -s "$W/semgrep-p-$rs.yaml" ]; then
    EXTRA+=(--extra "p/$rs=$(grep -c '^- id:' "$W/semgrep-p-$rs.yaml")=$card")
  fi
done
cd "$EVAL"

# ---- tables --------------------------------------------------------------------
mkdir -p "$OUT/per-test"
cp "$RUN"/scorecard/Benchmark_*_Scorecard_for_*.csv "$OUT/per-test/"
python3 - "$RUN/meta.json" <<PY
import json, os, platform, sys, hashlib
def sha(p): return hashlib.sha256(open(p, "rb").read()).hexdigest()
cpu = next((l.split(":", 1)[1].strip() for l in open("/proc/cpuinfo") if l.startswith("model name")), platform.processor())
mem = next((int(l.split()[1]) // 1024 // 1024 for l in open("/proc/meminfo") if l.startswith("MemTotal")), 0)
json.dump({
  "benchmark": "OWASP Benchmark for Python",
  "benchmark_version": "v0.1",
  "benchmark_commit": "$(git -C "$BENCH" rev-parse HEAD)",
  "scorer_commit": "$(git -C "$W/BenchmarkUtils" rev-parse HEAD)",
  "usie_commit": "$(git -C "$ROOT" rev-parse HEAD)$(git -C "$ROOT" diff --quiet HEAD -- engines services internal || echo '+changes')",
  "tools": {"bandit": "$BANDIT_VERSION", "semgrep": "$SEMGREP_VERSION", "usie": "$USIE_VERSION"},
  "semgrep_ruleset": "p/$SEMGREP_RULESET",
  "semgrep_ruleset_sha256": sha("$(semgrep_rules $SEMGREP_RULESET)"),
  "usie_baseline_commit": "$BASELINE_COMMIT",
  "times": {"Bandit": ${TIMES[Bandit]}, "Semgrep_OSS": ${TIMES[Semgrep]}, "USIE_baseline": ${TIMES[USIE_baseline]}, "USIE_syntactic": ${TIMES[USIE_syntactic]}, "USIE_dataflow": ${TIMES[USIE_dataflow]}},
  "machine": f"{os.cpu_count()} x {cpu}, {mem} GiB RAM, {platform.system()} {platform.release()}",
}, open(sys.argv[1], "w"), indent=1)
PY
python3 "$EVAL/owasp/tables.py" --expected "$BENCH/expectedresults-0.1.csv" --scorecards "$RUN/scorecard" \
  --tool "Bandit=Bandit $BANDIT_VERSION" \
  --tool "Semgrep_OSS=Semgrep CE $SEMGREP_VERSION (p/$SEMGREP_RULESET)" \
  --tool "USIE_baseline=USIE, rules before this work" \
  --tool "USIE_syntactic=USIE, syntactic rules" \
  --tool "USIE_dataflow=USIE, data-flow" \
  "${EXTRA[@]}" --meta "$RUN/meta.json" --out "$OUT"
cp "$RUN/meta.json" "$OUT/meta.json"
echo "results: $OUT/tables.md"

# ---- RQ3: call relationships on the PyCG micro-benchmark -----------------------
echo "running USIE on the PyCG micro-benchmark"
PYCG=$W/PyCG/evaluation/micro-benchmark/snippets
PYCG_OUT=$EVAL/results/pycg-micro
mkdir -p "$PYCG_OUT"
(cd "$ROOT" && go run ./evaluation/pycg/callgraph -engine "$W/bin/usie-engine" -snippets "$PYCG" -out "$W/pycg-usie.json" >/dev/null)
python3 - "$W/pycg-meta.json" <<PY
import json, sys
json.dump({
  "benchmark": "PyCG micro-benchmark",
  "benchmark_commit": "$(git -C "$W/PyCG" rev-parse HEAD)",
  "usie_commit": "$(git -C "$ROOT" rev-parse HEAD)$(git -C "$ROOT" diff --quiet HEAD -- engines services internal evaluation/pycg || echo '+changes')",
}, open(sys.argv[1], "w"), indent=1)
PY
python3 "$EVAL/pycg/score.py" --snippets "$PYCG" --usie "$W/pycg-usie.json" --out "$PYCG_OUT" \
  --comparison "$W/PyCG/evaluation/comparison/README.md" --meta "$W/pycg-meta.json"
cp "$W/pycg-usie.json" "$PYCG_OUT/usie-edges.json"
echo "results: $PYCG_OUT/tables.md"
