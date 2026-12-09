// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package org.jacoco.core.internal.analysis;

import java.io.BufferedOutputStream;
import java.io.File;
import java.io.IOException;
import java.io.OutputStream;
import java.io.PrintWriter;
import java.lang.reflect.Field;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.BitSet;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.stream.Stream;

import org.jacoco.asm.ClassReader;
import org.jacoco.asm.MethodVisitor;
import org.jacoco.asm.Opcodes;
import org.jacoco.asm.tree.AbstractInsnNode;
import org.jacoco.asm.tree.MethodNode;
import org.jacoco.core.data.ExecutionData;
import org.jacoco.core.data.ExecutionDataWriter;
import org.jacoco.core.internal.analysis.filter.Filters;
import org.jacoco.core.internal.data.CRC64;
import org.jacoco.core.internal.flow.ClassProbesAdapter;
import org.jacoco.core.internal.flow.MethodProbesVisitor;
import org.jacoco.core.internal.instr.InstrSupport;
import org.jacoco.core.tools.ExecFileLoader;

/**
 * Names which arm of each branch instruction a set of exec files covered, and merges exec
 * files canonically. JaCoCo's public analysis API stops at per-line counts, so this runs
 * JaCoCo's own probe flow and filters, and reads the result per instruction before they are
 * summed. It lives in JaCoCo's package because the classes it needs are package-private, so
 * it is tied to one JaCoCo version (0.8.15, rubric/toolchain.lock). It only reads class files
 * and exec files; it runs nothing else.
 *
 * <pre>
 * BranchProbes merge OUT.exec IN.exec...
 * BranchProbes report CLASSDIR BRANCHES.tsv METHODS.tsv ARMS.tsv IN.exec...
 * </pre>
 *
 * An argument {@code @FILE} stands for the paths in FILE, one per line.
 *
 * <p>merge ORs the probes of every input and writes them with no session block, classes in
 * unsigned class id order, so the same probes always give the same bytes. It fails if one
 * class id appears with two probe counts or names.
 *
 * <p>report ORs every input, walks every class under CLASSDIR in sorted path order and writes
 * three tables with no header. It fails, writing nothing it can be trusted for, if the exec data
 * holds a class id that no class under CLASSDIR has: probes from another build would otherwise
 * drop out of the count silently. BRANCHES: class, method, descriptor, instruction ordinal (real
 * opcodes only), opcode, line, branch count, covered arms (comma separated, "-" for none). For
 * a conditional, arm 0 falls through and arm 1 jumps; for a switch, arm 0 is the default.
 * METHODS: class, method, descriptor, instructions, covered instructions, branches, covered
 * branches, for every method JaCoCo reports (one with at least one unfiltered instruction).
 * ARMS: class, method, descriptor, instruction ordinal, every arm number of the instruction
 * (comma separated), one row per BRANCHES row. Arm numbers are JaCoCo's: dense for a two-way
 * branch, a switch without probes and branches a filter replaced, but the position of each
 * distinct target among default and cases for a switch with probes, so they can have gaps.
 * They are read from a second analysis of the class with every probe set, where every arm is
 * covered.
 */
public final class BranchProbes {

  private BranchProbes() {}

  public static void main(final String[] args) throws Exception {
    if (args.length >= 2 && "merge".equals(args[0])) {
      merge(args[1], inputs(args, 2));
    } else if (args.length >= 5 && "report".equals(args[0])) {
      report(Path.of(args[1]), args[2], args[3], args[4], inputs(args, 5));
    } else {
      System.err.println("usage: BranchProbes merge OUT IN... | report CLASSDIR BRANCHES METHODS ARMS IN...");
      System.exit(2);
    }
  }

  private static List<String> inputs(final String[] args, final int from) throws IOException {
    final List<String> out = new ArrayList<>();
    for (int i = from; i < args.length; i++) {
      if (args[i].startsWith("@")) {
        for (final String line : Files.readAllLines(Path.of(args[i].substring(1)), StandardCharsets.UTF_8)) {
          if (!line.isEmpty()) {
            out.add(line);
          }
        }
      } else {
        out.add(args[i]);
      }
    }
    return out;
  }

  private static ExecFileLoader load(final List<String> inputs) throws IOException {
    final ExecFileLoader loader = new ExecFileLoader();
    for (final String in : inputs) {
      // ExecutionDataStore ORs a class that is already present and throws when its probe
      // count or name differs: the same class id from two different builds.
      loader.load(new File(in));
    }
    return loader;
  }

  private static void merge(final String out, final List<String> inputs) throws IOException {
    final ExecFileLoader loader = load(inputs);
    final List<ExecutionData> all = new ArrayList<>(loader.getExecutionDataStore().getContents());
    all.sort((a, b) -> Long.compareUnsigned(a.getId(), b.getId()));
    try (OutputStream os = new BufferedOutputStream(Files.newOutputStream(Path.of(out)))) {
      final ExecutionDataWriter w = new ExecutionDataWriter(os);
      for (final ExecutionData d : all) {
        w.visitClassExecution(d);
      }
      w.flush();
    }
  }

  // Probes indexed by id; larger than any class's probe count, all set.
  private static final boolean[] ALL = new boolean[1 << 20];

  static {
    java.util.Arrays.fill(ALL, true);
  }

  private static void report(final Path root, final String branches, final String methods, final String arms,
      final List<String> inputs) throws IOException {
    final ExecFileLoader loader = load(inputs);
    final List<Path> files = new ArrayList<>();
    try (Stream<Path> s = Files.walk(root)) {
      s.filter(p -> p.toString().endsWith(".class")).sorted().forEach(files::add);
    }
    final Set<Long> seen = new HashSet<>();
    try (PrintWriter bout = new PrintWriter(branches, StandardCharsets.UTF_8);
        PrintWriter mout = new PrintWriter(methods, StandardCharsets.UTF_8);
        PrintWriter aout = new PrintWriter(arms, StandardCharsets.UTF_8)) {
      for (final Path f : files) {
        final byte[] bytes = Files.readAllBytes(f);
        final ClassReader reader = InstrSupport.classReaderFor(bytes);
        final long id = CRC64.classId(bytes);
        seen.add(id);
        if ((reader.getAccess() & (Opcodes.ACC_MODULE | Opcodes.ACC_SYNTHETIC)) != 0) {
          continue;
        }
        final ExecutionData data = loader.getExecutionDataStore().get(id);
        final boolean[] probes = null == data ? null : data.getProbes();
        final ClassCoverageImpl cov = new ClassCoverageImpl(reader.getClassName(), id, false);
        reader.accept(new ClassProbesAdapter(new Capture(cov, probes, reader.getClassName(), bout, mout, false), false), 0);
        final ClassCoverageImpl all = new ClassCoverageImpl(reader.getClassName(), id, false);
        reader.accept(new ClassProbesAdapter(new Capture(all, ALL, reader.getClassName(), aout, null, true), false), 0);
      }
    }
    final List<String> unmatched = new ArrayList<>();
    for (final ExecutionData d : loader.getExecutionDataStore().getContents()) {
      if (!seen.contains(d.getId())) {
        unmatched.add(String.format("%016x %s", d.getId(), d.getName()));
      }
    }
    if (!unmatched.isEmpty()) {
      unmatched.sort(null);
      System.err.println("BranchProbes report: " + unmatched.size() + " exec classes match no class under " + root
          + " (another build?):");
      for (final String u : unmatched) {
        System.err.println("  " + u);
      }
      System.exit(1);
    }
  }

  private static final class Capture extends ClassAnalyzer {
    private final boolean[] probes;
    private final String className;
    private final PrintWriter bout;
    private final PrintWriter mout;
    private final boolean armsOnly;

    Capture(final ClassCoverageImpl cov, final boolean[] probes, final String className, final PrintWriter bout,
        final PrintWriter mout, final boolean armsOnly) {
      super(cov, probes, new StringPool());
      this.probes = probes;
      this.className = className;
      this.bout = bout;
      this.mout = mout;
      this.armsOnly = armsOnly;
    }

    @Override
    public MethodProbesVisitor visitMethod(final int access, final String name, final String desc,
        final String signature, final String[] exceptions) {
      final InstructionsBuilder builder = new InstructionsBuilder(probes);
      return new MethodAnalyzer(builder) {
        @Override
        public void accept(final MethodNode node, final MethodVisitor visitor) {
          super.accept(node, visitor);
          try {
            emit(name, desc, signature, builder, node);
          } catch (final ReflectiveOperationException e) {
            throw new IllegalStateException(e);
          }
        }
      };
    }

    @SuppressWarnings("unchecked")
    private void emit(final String name, final String desc, final String signature, final InstructionsBuilder builder,
        final MethodNode node) throws ReflectiveOperationException {
      final MethodCoverageCalculator calc = new MethodCoverageCalculator(builder.getInstructions());
      Filters.all().filter(node, this, calc);
      final MethodCoverageImpl mc = new MethodCoverageImpl(name, desc, signature);
      calc.calculate(mc);
      final Map<AbstractInsnNode, Instruction> insns =
          (Map<AbstractInsnNode, Instruction>) field(MethodCoverageCalculator.class, "instructions").get(calc);
      final Set<AbstractInsnNode> ignored =
          (Set<AbstractInsnNode>) field(MethodCoverageCalculator.class, "ignored").get(calc);
      final Field covered = field(Instruction.class, "coveredBranches");
      int ordinal = 0;
      for (AbstractInsnNode n = node.instructions.getFirst(); null != n; n = n.getNext()) {
        if (n.getOpcode() < 0) {
          continue;
        }
        final Instruction insn = insns.get(n);
        if (null != insn && !ignored.contains(n) && insn.getBranchCounter().getTotalCount() > 0) {
          if (armsOnly) {
            bout.print(className + '\t' + name + '\t' + desc + '\t' + ordinal + '\t' + arms((BitSet) covered.get(insn)) + '\n');
            ordinal++;
            continue;
          }
          bout.print(className + '\t' + name + '\t' + desc + '\t' + ordinal + '\t' + n.getOpcode() + '\t' + insn.getLine()
              + '\t' + insn.getBranchCounter().getTotalCount() + '\t' + arms((BitSet) covered.get(insn)) + '\n');
        }
        ordinal++;
      }
      // JaCoCo's ClassAnalyzer reports a method only when it has an unfiltered instruction.
      if (!armsOnly && mc.getInstructionCounter().getTotalCount() > 0) {
        mout.print(className + '\t' + name + '\t' + desc + '\t' + mc.getInstructionCounter().getTotalCount() + '\t'
            + mc.getInstructionCounter().getCoveredCount() + '\t' + mc.getBranchCounter().getTotalCount() + '\t'
            + mc.getBranchCounter().getCoveredCount() + '\n');
      }
    }

    private static String arms(final BitSet b) {
      if (b.isEmpty()) {
        return "-";
      }
      final StringBuilder sb = new StringBuilder();
      for (int i = b.nextSetBit(0); i >= 0; i = b.nextSetBit(i + 1)) {
        if (sb.length() > 0) {
          sb.append(',');
        }
        sb.append(i);
      }
      return sb.toString();
    }

    private static Field field(final Class<?> c, final String name) throws NoSuchFieldException {
      final Field f = c.getDeclaredField(name);
      f.setAccessible(true);
      return f;
    }
  }
}
