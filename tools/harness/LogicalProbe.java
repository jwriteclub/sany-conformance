// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

import java.util.Set;

import tla2sany.drivers.SANY;
import tla2sany.drivers.SanyExitCode;
import tla2sany.drivers.SanySettings;
import tla2sany.modanalyzer.SpecObj;
import tla2sany.output.LogLevel;
import tla2sany.output.SilentSanyOutput;
import tla2sany.semantic.ErrorCode;

/**
 * The logical coverage harness (scripts/coverage, docs/coverage.md). It parses one spec with
 * SANY.parse under each of the seven settings in rubric/coverage.conf, in that fixed order,
 * with an output that formats every message as SimpleSanyOutput would, then discards the
 * text (so message formatting, and the toString of its arguments, counts), and prints one
 * result record per setting. It calls nothing else in
 * tla2tools: the stock methods it invokes are exactly the "entries logical" rows of
 * cmd/staticreach/scopes.conf, which a test checks against this class's bytecode.
 *
 * <pre>
 * LogicalProbe Root.tla          every setting, in order
 * LogicalProbe Root.tla I        only setting I (to measure state carried between settings)
 * </pre>
 *
 * The working directory is a private copy of the case. Output: "R\t&lt;i&gt;\texit\t&lt;code&gt;" or
 * "R\t&lt;i&gt;\tthrow\t&lt;class&gt;" per setting, then "DONE". It exits 0 so that the JaCoCo agent
 * writes its exec file on shutdown.
 */
public final class LogicalProbe extends SilentSanyOutput {

  private LogicalProbe() {
    super();
  }

  /** Formats the message as SimpleSanyOutput.log does (String.format with the args, which runs
   * their toString), then discards the text. getStream is SilentSanyOutput's. */
  @Override
  public void log(final LogLevel level, final String format, final Object... args) {
    if (0 != args.length) {
      String.format(format, args);
    }
  }

  public static void main(final String[] args) {
    final Set<ErrorCode> all = Set.of(ErrorCode.values());
    final SanySettings[] matrix = {
      SanySettings.defaultSettings(), // 0 D
      new SanySettings(false, false, false, true), // 1 SYN
      new SanySettings(true, false, false, true), // 2 NOLEVEL
      SanySettings.validAstSettings(), // 3 NOLINT
      new SanySettings(true, true, true, false), // 4 NOPCAL
      new SanySettings(true, true, true, true, Set.of(), all), // 5 ELEV
      new SanySettings(true, true, true, true, all, Set.of()), // 6 SUPP
    };
    final String root = args[0];
    int from = 0;
    int to = matrix.length;
    if (args.length > 1) {
      from = Integer.parseInt(args[1]);
      to = from + 1;
    }
    for (int i = from; i < to; i++) {
      try {
        final SpecObj spec = new SpecObj(root, null);
        final SanyExitCode c = SANY.parse(spec, root, new LogicalProbe(), matrix[i]);
        System.out.println("R\t" + i + "\texit\t" + c.code());
      } catch (final Throwable t) {
        System.out.println("R\t" + i + "\tthrow\t" + t.getClass().getName());
      }
    }
    System.out.println("DONE");
    System.out.flush();
    System.exit(0);
  }
}
