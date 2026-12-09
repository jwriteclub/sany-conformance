// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package fx;

/** The library the count fixture measures. */
public final class Lib {
  private Lib() {}

  public static int classify(final int x) {
    if (x < 0) {
      return -1;
    }
    switch (x) {
      case 0:
        return 0;
      case 1:
      case 2:
        return 1;
      case 7:
        return 7;
      default:
        break;
    }
    if (debug()) {
      dump(x);
    }
    return x > 100 ? 2 : 3;
  }

  static boolean debug() {
    return Boolean.getBoolean("fx.debug");
  }

  static void dump(final int x) {
    System.out.println(x > 5 ? "big" : "small");
  }

  public static int unused(final int y) {
    return y > 0 ? 1 : 0;
  }
}
