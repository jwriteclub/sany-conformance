// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package esc;

// The external harness case (escape_test.go): the entries are ExtDriver.run and the
// two constructors, as if a harness made the outputs, possibly as its own subclasses.
// A subclass of ExtOut may override log and get the argument; FinalOut has none.
public class Ext {
  public static void run(ExtOut out, FinalOut fo) {
    out.log(new KeepExtArg());
    fo.log(new LocalExtArg());
    // Native code may return an object it holds (a reviewer's counterexample).
    KeepNativeResult n = NativeHolder.make();
  }

  // An array parameter's element may be a harness object too (a reviewer's).
  public static void runAll(ArrOut[] outs) {
    outs[0].log(new KeepArrArg());
  }

  // The harness holds the receiver of an instance entry (a reviewer's).
  public void entry() {}

  @Override public String toString() { return "Ext"; }
}

class NativeHolder {
  static native KeepNativeResult make();
}

class KeepNativeResult {
  @Override public String toString() { return "KeepNativeResult"; }
}

class ArrOut {
  public void log(KeepArrArg a) {}
}

class KeepArrArg {
  @Override public String toString() { return "KeepArrArg"; }
}

// A handle to FieldSub must reach the inherited field (a reviewer's).
class FieldBase {
  HandleFieldType f;
}

class FieldSub extends FieldBase {
  void m() {}
}

class HandleFieldType {}

class ExtOut {
  public KeepExtArg last;

  public ExtOut() {}

  public void log(KeepExtArg a) {}
}

final class FinalOut {
  public FinalOut() {}

  public void log(LocalExtArg a) {}
}

class KeepExtArg {
  @Override public String toString() { return "KeepExtArg"; }
}

class LocalExtArg {
  @Override public String toString() { return "LocalExtArg"; }
}

interface Hidden {}

// A harness class that implements an interface no entry names: count must refuse it.
class BadProbe extends ExtOut implements Hidden {}

// A harness class that reads an application field (a reviewer's counterexample):
// S5 must refuse it.
class FieldProbe {
  static Object peek(ExtOut o) { return o.last; }
}

// A harness class the gate accounts for.
class GoodProbe extends ExtOut {
  @Override public void log(KeepExtArg a) { String.valueOf(a); }
}
