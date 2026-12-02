/**
 * OWASP BenchmarkUtils reader for USIE's SARIF output, in the style of the
 * project's CodeQL and Semgrep SARIF readers: CWE numbers come from the
 * rules' "external/cwe/cwe-N" tags, first tag per rule, without remapping.
 *
 * evaluation/owasp/install-scorer.sh adds this file to a pinned checkout of
 * BenchmarkUtils before building it.
 */
package org.owasp.benchmarkutils.score.parsers.sarif;

public class UsieReader extends SarifReader {

    public UsieReader() {
        super("USIE", false, CweSourceType.TAG);
    }
}
