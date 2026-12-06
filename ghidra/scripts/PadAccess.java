// Lists code that touches the lockstep pad table and the half each access uses.
//
// Usage: PadAccess.java OUTPUT.txt WORLDMAP.tsv
// The table at 0x009726fc holds 16 pad slots of 0x224 bytes, eight per
// console. Each slot has two 0x110-byte halves: +0x004 holds the input the
// lockstep step applied, +0x114 the local console's raw pad. The report lists
// every function that references the table with the slot fields it touches,
// then every call to a function that takes (slot, half) with the constant
// half when one is known. Functions marked * are in the simulation map.
// @category Research

import java.io.BufferedReader;
import java.io.FileReader;
import java.io.PrintWriter;
import java.util.HashSet;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;

import ghidra.app.plugin.core.analysis.ConstantPropagationContextEvaluator;
import ghidra.app.script.GhidraScript;
import ghidra.program.model.address.Address;
import ghidra.program.model.listing.Function;
import ghidra.program.model.listing.Instruction;
import ghidra.program.model.listing.InstructionIterator;
import ghidra.program.model.symbol.Reference;
import ghidra.program.util.SymbolicPropogator;

public class PadAccess extends GhidraScript {
    private static final long TABLE = 0x009726fcL, SLOT = 0x224, HALF = 0x110, SLOTS = 16;

    @Override
    protected void run() throws Exception {
        String[] args = getScriptArgs();
        Set<Long> sim = new HashSet<>();
        try (BufferedReader in = new BufferedReader(new FileReader(args[1]))) {
            in.readLine();
            for (String line; (line = in.readLine()) != null;) sim.add(Long.decode(line.split("\t")[2]));
        }
        Map<Long, Set<String>> users = new TreeMap<>();
        InstructionIterator all = currentProgram.getListing().getInstructions(true);
        while (all.hasNext()) {
            Instruction insn = all.next();
            for (Reference ref : insn.getReferencesFrom()) {
                long a = ref.getToAddress().getOffset();
                if (a < TABLE || a >= TABLE + SLOTS * SLOT) continue;
                Function f = getFunctionContaining(insn.getAddress());
                if (f == null) continue;
                long within = (a - TABLE) % SLOT;
                String half = within >= 4 + HALF ? "raw" : within >= 4 ? "applied" : "slot";
                long field = within >= 4 + HALF ? within - 4 - HALF : within >= 4 ? within - 4 : within;
                users.computeIfAbsent(f.getEntryPoint().getOffset(), k -> new TreeSet<>())
                    .add(String.format("%s+0x%x", half, field));
            }
        }
        try (PrintWriter out = new PrintWriter(args[0])) {
            out.println("== functions referencing the pad table (half+field)");
            for (Map.Entry<Long, Set<String>> e : users.entrySet()) {
                out.printf("0x%08x%s  %s%n", e.getKey(), sim.contains(e.getKey()) ? "*" : "", String.join(" ", e.getValue()));
            }
            out.println();
            out.println("== calls to those functions: a0 a1 a2 (? = unknown, arg = caller's own argument)");
            for (Long entry : users.keySet()) {
                Function target = getFunctionAt(toAddr(entry));
                if (target == null) continue;
                for (Reference ref : getReferencesTo(target.getEntryPoint())) {
                    if (!ref.getReferenceType().isCall()) continue;
                    Address site = ref.getFromAddress();
                    Function caller = getFunctionContaining(site);
                    if (caller == null) continue;
                    SymbolicPropogator p = new SymbolicPropogator(currentProgram);
                    p.flowConstants(caller.getEntryPoint(), caller.getBody(), new ConstantPropagationContextEvaluator(monitor, true), false, monitor);
                    Address after = site.add(8);
                    StringBuilder vals = new StringBuilder();
                    for (String reg : new String[] {"a0", "a1", "a2"}) {
                        SymbolicPropogator.Value v = p.getRegisterValue(after, currentProgram.getRegister(reg));
                        String s = "?";
                        if (v != null && !v.isRegisterRelativeValue()) s = Long.toString(v.getValue());
                        else if (v != null && v.getRelativeRegister().getName().startsWith("a")) s = "arg:" + v.getRelativeRegister().getName();
                        vals.append(' ').append(s);
                    }
                    long c = caller.getEntryPoint().getOffset();
                    out.printf("0x%08x -> 0x%08x  from 0x%08x%s %s%n", site.getOffset(), entry, c, sim.contains(c) ? "*" : "", vals);
                }
            }
        }
        println("Wrote " + args[0]);
    }
}
