// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package esc;

import java.util.ArrayList;
import java.util.Iterator;
import java.util.List;
import java.util.Set;
import java.util.TreeSet;
import java.util.function.Supplier;
import java.util.stream.Collectors;
import java.util.stream.Stream;

// The escape gate fixture (escape_test.go). Every class below overrides a JDK
// callback that records its name when it runs. Main.main reaches each channel by
// which a reference can reach the JDK; the Keep* classes must keep their callbacks
// and the Local* classes, which never escape, must lose them. Run, main prints the
// callbacks that ran, so the test also checks that the gate keeps every one of them.
public class Main {
  static final Set<String> RAN = new TreeSet<>();

  static String ran(String what) {
    RAN.add(what);
    return what;
  }

  static Object sink;
  static Local5 appSlot;

  public static void main(String[] args) {
    // 1. A lambda returning an application object: the JDK gets it back.
    List<Object> a = Stream.of(1).map(x -> new KeepLambda()).collect(Collectors.toList());
    String.valueOf(a.size());
    // 2. A method reference to an application method.
    List<Object> b = Stream.of(1).map(Main::mk).collect(Collectors.toList());
    // 3. A constructor reference.
    List<Object> c = Stream.of(1).map(KeepCtorRef::new).collect(Collectors.toList());
    // 4. An array constructor reference: the element type escapes.
    KeepArrayElem keepLocal = new KeepArrayElem();
    Object[] arr = Stream.<KeepArrayElem>empty().toArray(KeepArrayElem[]::new);
    // 5. A record with an application-typed component: ObjectMethods reads it.
    String rec = new KeepRecord(new KeepComponent()).toString();
    // 6. An argument of a JDK method.
    List<Object> list = new ArrayList<>();
    list.add(new KeepJdkArg());
    // 7. Stored into a JDK-typed field, and into an array element.
    sink = new KeepJdkField();
    Object[] slots = new Object[1];
    slots[0] = new KeepArrayStore();
    // 8. Returned as Object.
    Object r = asObject();
    // 9. Thrown (a Throwable has a JDK superclass, so it is escaped anyway).
    try {
      throw new KeepThrown();
    } catch (KeepThrown e) {
      String.valueOf(e);
    }
    // 10. A subclass of a JDK class: inherited JDK code runs with this.
    KeepJdkSuper js = new KeepJdkSuper();
    // 11. A call of a method only Object declares (javac names Object as the
    // owner): Object.toString calls hashCode.
    String ih = new KeepInherited().toString();
    // 12. A JDK interface default: Iterator.forEachRemaining calls next.
    new KeepIterator().forEachRemaining(x -> {});
    // 13. A call through an application interface a lambda implements: the
    // JDK's generated method holds the argument, though its type is an
    // application class.
    Fn f = x -> {};
    f.take(new KeepSamArg());
    // 14. A lambda capture.
    KeepCaptured cap = new KeepCaptured();
    Supplier<String> s = () -> cap.toString();
    // 15. A class constant: the JDK can reflect on the class.
    KeepClassConst cc = new KeepClassConst();
    Class<?> k = KeepClassConst.class;
    // 16. A merge widens to Object, then the JDK gets it.
    Object m = args.length > 100 ? new KeepMerged() : "x";
    list.add(m);
    // 17. Varargs: String.format receives an Object[].
    String fmt = String.format("%s", new KeepVarArg());
    // 18. super.toString() resolves statically to Object.toString, though
    // selection over the subtypes of SuperCallBase finds only an override.
    String sup = new KeepSuperCall().viaSuper();
    // 19. String concatenation.
    String cat = "" + new KeepConcat();
    // 20. A JDK proxy answers a call through an application interface whose Class
    // the JDK holds (a reviewer's counterexample): the handler gets the argument.
    Op p = (Op) java.lang.reflect.Proxy.newProxyInstance(Op.class.getClassLoader(), new Class<?>[] {Op.class},
        (proxy, method, xs) -> String.valueOf(xs[0]));
    p.run(new KeepProxyArg());
    // 21. An object a JDK-called method returns (a reviewer's counterexample): javac's
    // bridge get(I)Object returns it as Object. AbstractCollection.toString
    // stringifies it.
    String lst = String.valueOf(new KeepList());

    // Never escaping: kept in locals, app-typed parameters, fields and returns.
    Local1 l1 = new Local1();
    l1.work();
    takesApp(new Local2());
    Local3 l3 = makeLocal3();
    appSlot = new Local5();
    LocalBase lb = new LocalSub();
    lb.work();

    // Stringify everything the JDK holds, so the callbacks run.
    String all = String.valueOf(a) + b + c + arr.length + rec + list + sink + slots[0] + r + js.size() + ih + s.get() + fmt + sup + cat;
    for (String x : RAN) {
      System.out.println(x);
    }
  }

  static KeepMethodRef mk(Integer i) {
    return new KeepMethodRef();
  }

  static Object asObject() {
    return new KeepReturned();
  }

  static void takesApp(Local2 l) {
    l.work();
  }

  static Local3 makeLocal3() {
    return new Local3();
  }
}

class KeepList extends java.util.AbstractList<KeepElem> {
  @Override public KeepElem get(int i) { return new KeepElem(); }
  @Override public int size() { return 1; }
}

class KeepElem {
  @Override public String toString() { return Main.ran("KeepElem.toString"); }
}

interface Op {
  void run(KeepProxyArg a);
}

class KeepProxyArg {
  @Override public String toString() { return Main.ran("KeepProxyArg.toString"); }
}

interface Fn {
  void take(KeepSamArg a);
}

class KeepLambda {
  @Override public String toString() { return Main.ran("KeepLambda.toString"); }
}

class KeepMethodRef {
  @Override public String toString() { return Main.ran("KeepMethodRef.toString"); }
}

class KeepCtorRef {
  KeepCtorRef(Integer i) {}
  @Override public String toString() { return Main.ran("KeepCtorRef.toString"); }
}

class KeepArrayElem {
  @Override public String toString() { return Main.ran("KeepArrayElem.toString"); }
}

record KeepRecord(KeepComponent component) {}

class KeepComponent {
  @Override public String toString() { return Main.ran("KeepComponent.toString"); }
}

class KeepJdkArg {
  @Override public String toString() { return Main.ran("KeepJdkArg.toString"); }
}

class KeepJdkField {
  @Override public String toString() { return Main.ran("KeepJdkField.toString"); }
}

class KeepArrayStore {
  @Override public String toString() { return Main.ran("KeepArrayStore.toString"); }
}

class KeepReturned {
  @Override public String toString() { return Main.ran("KeepReturned.toString"); }
}

class KeepThrown extends RuntimeException {
  @Override public String toString() { return Main.ran("KeepThrown.toString"); }
}

class KeepJdkSuper extends java.util.AbstractList<Object> {
  @Override public Object get(int i) { return null; }
  @Override public int size() { Main.ran("KeepJdkSuper.size"); return 0; }
}

class KeepInherited {
  @Override public int hashCode() { Main.ran("KeepInherited.hashCode"); return 1; }
}

class KeepIterator implements Iterator<Object> {
  private int left = 1;
  @Override public boolean hasNext() { Main.ran("KeepIterator.hasNext"); return left > 0; }
  @Override public Object next() { Main.ran("KeepIterator.next"); left--; return null; }
}

class KeepSamArg {
  @Override public String toString() { return Main.ran("KeepSamArg.toString"); }
}

class KeepCaptured {
  @Override public String toString() { return Main.ran("KeepCaptured.toString"); }
}

class KeepClassConst {
  @Override public String toString() { return Main.ran("KeepClassConst.toString"); }
}

class KeepMerged {
  @Override public String toString() { return Main.ran("KeepMerged.toString"); }
}

class KeepVarArg {
  @Override public String toString() { return Main.ran("KeepVarArg.toString"); }
}

abstract class SuperCallBase {}

class KeepSuperCall extends SuperCallBase {
  String viaSuper() { return super.toString(); }
  @Override public String toString() { return "KeepSuperCall"; }
  @Override public int hashCode() { Main.ran("KeepSuperCall.hashCode"); return 2; }
}

class KeepConcat {
  @Override public String toString() { return Main.ran("KeepConcat.toString"); }
}

class Local1 {
  void work() {}
  @Override public String toString() { return Main.ran("Local1.toString"); }
}

class Local2 {
  void work() {}
  @Override public String toString() { return Main.ran("Local2.toString"); }
}

class Local3 {
  @Override public String toString() { return Main.ran("Local3.toString"); }
}

class Local5 {
  @Override public String toString() { return Main.ran("Local5.toString"); }
}

abstract class LocalBase {
  abstract void work();
}

class LocalSub extends LocalBase {
  @Override void work() {}
  @Override public String toString() { return Main.ran("LocalSub.toString"); }
}
