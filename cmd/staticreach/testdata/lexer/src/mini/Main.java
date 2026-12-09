// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

package mini;

import java.io.StringReader;
import java.security.MessageDigest;

/**
 * Runs the token manager on every string over an alphabet up to a length, in order, and prints
 * the number of strings and a digest of what it returned: the kind and image of each token, or
 * the error. With "show" as the first argument it prints the result for each further argument.
 * With "after", an alphabet and words, it runs every prefix of every word followed by up to two
 * characters of the alphabet, and prints nothing.
 */
public final class Main {

  private Main() {}

  static String lex(final String s) {
    final StringBuilder out = new StringBuilder();
    final MiniTokenManager tm = new MiniTokenManager(new SimpleCharStream(new StringReader(s)));
    try {
      for (int i = 0; i < 100; i++) {
        final Token t = tm.getNextToken();
        out.append(t.kind).append(':').append(t.image).append(' ');
        if (t.kind == 0) {
          break;
        }
      }
    } catch (TokenMgrError e) {
      out.append("error ").append(e.getMessage());
    }
    return out.toString();
  }

  public static void main(final String[] args) throws Exception {
    if (args[0].equals("show")) {
      for (int i = 1; i < args.length; i++) {
        System.out.println(lex(args[i]));
      }
      return;
    }
    if (args[0].equals("after")) {
      final String tails = args[1];
      for (int i = 2; i < args.length; i++) {
        for (int n = 0; n <= args[i].length(); n++) {
          final String prefix = args[i].substring(0, n);
          lex(prefix);
          for (final char x : tails.toCharArray()) {
            lex(prefix + x);
            for (final char y : tails.toCharArray()) {
              lex(prefix + x + y);
            }
          }
        }
      }
      return;
    }
    final char[] alphabet = args[0].toCharArray();
    final int max = Integer.parseInt(args[1]);
    final MessageDigest md = MessageDigest.getInstance("SHA-256");
    long n = 0;
    final int[] idx = new int[max];
    for (int len = 0; len <= max; len++) {
      java.util.Arrays.fill(idx, 0);
      while (true) {
        final char[] s = new char[len];
        for (int i = 0; i < len; i++) {
          s[i] = alphabet[idx[i]];
        }
        md.update(lex(new String(s)).getBytes("UTF-8"));
        md.update((byte) '\n');
        n++;
        int k = len - 1;
        while (k >= 0 && ++idx[k] == alphabet.length) {
          idx[k--] = 0;
        }
        if (k < 0) {
          break;
        }
      }
    }
    final StringBuilder hex = new StringBuilder();
    for (final byte b : md.digest()) {
      hex.append(String.format("%02x", b));
    }
    System.out.println(n + " " + hex);
  }
}
