// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

/** The count fixture's harness: it calls fx.Lib.classify only. */
public final class FxProbe {
  private FxProbe() {}

  public static void main(final String[] args) {
    int sum = 0;
    for (final int x : new int[] {-3, 0, 2, 50, 500}) {
      sum += fx.Lib.classify(x);
    }
    System.out.println(sum);
    System.exit(0);
  }
}
