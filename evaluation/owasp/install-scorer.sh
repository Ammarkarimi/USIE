#!/usr/bin/env bash
# Builds the official OWASP Benchmark scorecard generator (BenchmarkUtils, as
# pinned in ../datasets.txt) with a SARIF reader for USIE, and installs it in
# the local Maven repository. Needs Java 11+ and Maven.
set -euo pipefail
cd "$(dirname "$0")/.."
src=.work/BenchmarkUtils
[ -d "$src" ] || ./fetch.sh
parsers=$src/plugin/src/main/java/org/owasp/benchmarkutils/score/parsers
cp owasp/UsieReader.java "$parsers/sarif/UsieReader.java"
if ! grep -q "new UsieReader()" "$parsers/Reader.java"; then
  sed -i 's/^\(\s*\)new ThunderScanReader(),/\1new ThunderScanReader(),\n\1new UsieReader(),/' "$parsers/Reader.java"
  sed -i 's/^import org.owasp.benchmarkutils.score.parsers.sarif.SnykReader;/&\nimport org.owasp.benchmarkutils.score.parsers.sarif.UsieReader;/' "$parsers/Reader.java"
fi
grep -q "new UsieReader()" "$parsers/Reader.java"
(cd "$src" && mvn -q -B install -DskipTests -Dspotless.check.skip=true -Dspotless.apply.skip=true)
echo "BenchmarkUtils with the USIE reader is installed."
