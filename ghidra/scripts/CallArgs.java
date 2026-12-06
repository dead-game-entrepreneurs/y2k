// Prints the argument registers at every call to the given functions.
//
// Usage: CallArgs.java OUTPUT.txt WORLDMAP.tsv 0xTARGET [0xTARGET ...]
// The PS2 EABI passes the first eight integer arguments in a0-a3 and t0-t3.
// A value is "?" when constant propagation cannot resolve it and "arg:REG"
// when it is the caller's own incoming argument. Callers marked * are in the
// simulation map.
// @category Research

import java.io.BufferedReader;
import java.io.FileReader;
import java.io.PrintWriter;
import java.util.HashSet;
import java.util.Set;

import ghidra.app.plugin.core.analysis.ConstantPropagationContextEvaluator;
import ghidra.app.script.GhidraScript;
import ghidra.program.model.address.Address;
import ghidra.program.model.listing.Function;
import ghidra.program.model.symbol.Reference;
import ghidra.program.util.SymbolicPropogator;

public class CallArgs extends GhidraScript {
    private static final String[] REGS = {"a0", "a1", "a2", "a3", "t0", "t1"};

    @Override
    protected void run() throws Exception {
        String[] args = getScriptArgs();
        Set<Long> sim = new HashSet<>();
        try (BufferedReader in = new BufferedReader(new FileReader(args[1]))) {
            in.readLine();
            for (String line; (line = in.readLine()) != null;) sim.add(Long.decode(line.split("\t")[2]));
        }
        try (PrintWriter out = new PrintWriter(args[0])) {
            out.println("site target caller " + String.join(" ", REGS));
            for (int i = 2; i < args.length; i++) {
                Address target = toAddr(Long.decode(args[i]));
                for (Reference ref : getReferencesTo(target)) {
                    if (!ref.getReferenceType().isCall()) continue;
                    Address site = ref.getFromAddress();
                    Function caller = getFunctionContaining(site);
                    if (caller == null) continue;
                    SymbolicPropogator p = new SymbolicPropogator(currentProgram);
                    p.flowConstants(caller.getEntryPoint(), caller.getBody(), new ConstantPropagationContextEvaluator(monitor, true), false, monitor);
                    StringBuilder vals = new StringBuilder();
                    for (String reg : REGS) {
                        SymbolicPropogator.Value v = p.getRegisterValue(site.add(8), currentProgram.getRegister(reg));
                        String s = "?";
                        if (v != null && !v.isRegisterRelativeValue()) s = String.format("0x%x", v.getValue());
                        else if (v != null && v.getValue() == 0) s = "arg:" + v.getRelativeRegister().getName();
                        vals.append(' ').append(s);
                    }
                    long c = caller.getEntryPoint().getOffset();
                    out.printf("0x%08x 0x%08x 0x%08x%s%s%n", site.getOffset(), target.getOffset(), c, sim.contains(c) ? "*" : "", vals);
                }
            }
        }
        println("Wrote " + args[0]);
    }
}
