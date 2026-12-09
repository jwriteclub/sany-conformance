// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

import java.io.ByteArrayOutputStream;
import java.io.PrintStream;

import tla2sany.drivers.SANY;
import tla2sany.modanalyzer.SpecObj;

public class TwoParses174 {
    public static void main(String[] args) throws Exception {
        for (String f : args) {
            SpecObj spec = new SpecObj(f, null);
            Object code;
            try {
                code = SANY.frontEndMain(spec, f, new PrintStream(new ByteArrayOutputStream()));
            } catch (Exception e) {
                code = e.toString();
            }
            System.out.println(f + " -> " + code + " errorLevel=" + spec.getErrorLevel());
        }
    }
}
