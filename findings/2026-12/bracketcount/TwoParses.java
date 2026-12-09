// Copyright 2026 Christopher O'Connell
// SPDX-License-Identifier: Apache-2.0

import tla2sany.drivers.SANY;
import tla2sany.modanalyzer.SpecObj;
import tla2sany.output.SilentSanyOutput;
import tla2sany.drivers.SanySettings;

public class TwoParses {
    public static void main(String[] args) throws Exception {
        for (String f : args) {
            SpecObj spec = new SpecObj(f, null);
            Object code;
            try {
                code = SANY.parse(spec, f, new SilentSanyOutput(), SanySettings.defaultSettings());
            } catch (Exception e) {
                code = e.toString();
            }
            System.out.println(f + " -> " + code + " errorLevel=" + spec.getErrorLevel());
        }
    }
}
