// Lists the functions that reference an address range, with the offsets used.
//
// Usage: RangeRefs.java OUTPUT.txt WORLDMAP.tsv 0xSTART 0xEND [0xSTRIDE]
// With a stride, offsets are reported within one element. Functions marked *
// are in the simulation map.
// @category Research

import java.io.BufferedReader;
import java.io.FileReader;
import java.io.PrintWriter;
import java.util.HashSet;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;

import ghidra.app.script.GhidraScript;
import ghidra.program.model.listing.Function;
import ghidra.program.model.listing.Instruction;
import ghidra.program.model.listing.InstructionIterator;
import ghidra.program.model.symbol.Reference;

public class RangeRefs extends GhidraScript {
    @Override
    protected void run() throws Exception {
        String[] args = getScriptArgs();
        Set<Long> sim = new HashSet<>();
        try (BufferedReader in = new BufferedReader(new FileReader(args[1]))) {
            in.readLine();
            for (String line; (line = in.readLine()) != null;) sim.add(Long.decode(line.split("\t")[2]));
        }
        long start = Long.decode(args[2]), end = Long.decode(args[3]);
        long stride = args.length > 4 ? Long.decode(args[4]) : 0;
        Map<Long, Set<String>> users = new TreeMap<>();
        InstructionIterator it = currentProgram.getListing().getInstructions(true);
        while (it.hasNext()) {
            Instruction insn = it.next();
            for (Reference ref : insn.getReferencesFrom()) {
                long a = ref.getToAddress().getOffset();
                if (a < start || a >= end) continue;
                Function f = getFunctionContaining(insn.getAddress());
                if (f == null) continue;
                long off = stride > 0 ? (a - start) % stride : a - start;
                String kind = ref.getReferenceType().isWrite() ? "w" : ref.getReferenceType().isRead() ? "r" : "a";
                users.computeIfAbsent(f.getEntryPoint().getOffset(), k -> new TreeSet<>()).add(String.format("%s0x%x", kind, off));
            }
        }
        try (PrintWriter out = new PrintWriter(args[0])) {
            for (Map.Entry<Long, Set<String>> e : users.entrySet()) {
                out.printf("0x%08x%s  %s%n", e.getKey(), sim.contains(e.getKey()) ? "*" : "", String.join(" ", e.getValue()));
            }
        }
        println("Wrote " + args[0]);
    }
}
