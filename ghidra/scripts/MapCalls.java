// Maps the functions reachable from root addresses through direct calls and
// reports float and RNG statistics for each one.
//
// Usage: MapCalls.java OUTPUT.tsv LABEL=0xADDRESS [LABEL=0xADDRESS ...]
// Each row lists the first root (in argument order) that reaches the function
// and the call depth from it.
// @category Research

import java.io.PrintWriter;
import java.util.ArrayDeque;
import java.util.LinkedHashMap;
import java.util.Map;

import ghidra.app.script.GhidraScript;
import ghidra.program.model.address.Address;
import ghidra.program.model.listing.Function;
import ghidra.program.model.listing.Instruction;
import ghidra.program.model.listing.InstructionIterator;
import ghidra.program.model.mem.MemoryAccessException;
import ghidra.program.model.symbol.Reference;

public class MapCalls extends GhidraScript {
    // Gameplay RNG step and float wrapper, and the separate generator's wrapper.
    private static final long RNG_STEP = 0x004c6bf8L, RNG_FLOAT = 0x004c6c60L, OTHER_RNG = 0x004c6ce0L;

    private static final class Row {
        String root;
        int depth;
        Function fn;
    }

    @Override
    protected void run() throws Exception {
        String[] args = getScriptArgs();
        if (args.length < 2) throw new IllegalArgumentException("Usage: MapCalls.java OUTPUT.tsv LABEL=0xADDRESS ...");
        Map<Function, Row> rows = new LinkedHashMap<>();
        for (int a = 1; a < args.length; a++) {
            String[] parts = args[a].split("=", 2);
            Address start = toAddr(Long.decode(parts[1]));
            Function root = getFunctionAt(start);
            if (root == null) {
                // Targets reached only through pointer tables may never have
                // been made functions. The project is read-only, so this
                // analysis is not saved.
                if (getInstructionAt(start) == null) disassemble(start);
                root = createFunction(start, null);
            }
            if (root == null) root = getFunctionContaining(start);
            if (root == null) {
                println("No function at " + parts[1]);
                continue;
            }
            ArrayDeque<Function> queue = new ArrayDeque<>();
            ArrayDeque<Integer> depths = new ArrayDeque<>();
            queue.add(root);
            depths.add(0);
            while (!queue.isEmpty()) {
                Function fn = queue.poll();
                int depth = depths.poll();
                if (rows.containsKey(fn)) continue;
                Row row = new Row();
                row.root = parts[0];
                row.depth = depth;
                row.fn = fn;
                rows.put(fn, row);
                for (Function callee : fn.getCalledFunctions(monitor)) {
                    if (!rows.containsKey(callee) && !callee.getEntryPoint().getAddressSpace().isOverlaySpace()) {
                        queue.add(callee);
                        depths.add(depth + 1);
                    }
                }
            }
        }
        try (PrintWriter out = new PrintWriter(args[0])) {
            out.println("root\tdepth\taddress\tname\tinstructions\tfp_arith\tfp_compare\tfp_convert\trng_calls\trng_float_calls\tother_rng_calls\tindirect_calls\tcallers");
            for (Row row : rows.values()) {
                int instructions = 0, arith = 0, compare = 0, convert = 0, rng = 0, rngFloat = 0, otherRng = 0, indirect = 0;
                InstructionIterator it = currentProgram.getListing().getInstructions(row.fn.getBody(), true);
                while (it.hasNext()) {
                    Instruction insn = it.next();
                    instructions++;
                    int word;
                    try {
                        word = currentProgram.getMemory().getInt(insn.getAddress());
                    } catch (MemoryAccessException e) {
                        continue;
                    }
                    int op = word >>> 26, fmt = (word >>> 21) & 0x1f, fn = word & 0x3f;
                    if (op == 0x11 && fmt == 0x10) {
                        if (fn <= 4 || fn == 0x16 || (fn >= 0x18 && fn <= 0x1f)) arith++;
                        else if (fn >= 0x30) compare++;
                        else if (fn == 0x24) convert++;
                    } else if (op == 0x11 && fmt == 0x14 && fn == 0x20) {
                        convert++;
                    } else if (op == 0 && fn == 0x09) {
                        indirect++; // jalr
                    }
                    for (Reference ref : insn.getReferencesFrom()) {
                        if (!ref.getReferenceType().isCall()) continue;
                        long target = ref.getToAddress().getOffset();
                        if (target == RNG_STEP) rng++;
                        else if (target == RNG_FLOAT) rngFloat++;
                        else if (target == OTHER_RNG) otherRng++;
                    }
                }
                int callers = row.fn.getCallingFunctions(monitor).size();
                out.printf("%s\t%d\t0x%08x\t%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d%n", row.root, row.depth,
                    row.fn.getEntryPoint().getOffset(), row.fn.getName(), instructions, arith, compare, convert,
                    rng, rngFloat, otherRng, indirect, callers);
            }
        }
        println("Mapped " + rows.size() + " functions to " + args[0]);
    }
}
