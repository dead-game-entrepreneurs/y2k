// Walks direct callers upward from target functions to the functions that
// have no direct callers, then lists where those functions' addresses appear
// as data, such as vtables, task tables and callback registrations.
//
// Usage: CallerRoots.java OUTPUT.txt 0xADDRESS [0xADDRESS ...]
// @category Research

import java.io.PrintWriter;
import java.util.ArrayDeque;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.Map;
import java.util.Set;

import ghidra.app.script.GhidraScript;
import ghidra.program.model.address.Address;
import ghidra.program.model.listing.Function;
import ghidra.program.model.listing.Instruction;
import ghidra.program.model.mem.Memory;
import ghidra.program.model.symbol.Reference;

public class CallerRoots extends GhidraScript {
    @Override
    protected void run() throws Exception {
        String[] args = getScriptArgs();
        try (PrintWriter out = new PrintWriter(args[0])) {
            for (int a = 1; a < args.length; a++) {
                Function target = getFunctionContaining(toAddr(Long.decode(args[a])));
                if (target == null) {
                    out.println("== " + args[a] + " no function");
                    continue;
                }
                out.println("== " + target.getName() + " @ " + target.getEntryPoint());
                Map<Function, Function> parent = new LinkedHashMap<>();
                Set<Function> tops = new LinkedHashSet<>();
                ArrayDeque<Function> queue = new ArrayDeque<>();
                queue.add(target);
                parent.put(target, null);
                while (!queue.isEmpty() && parent.size() < 4000) {
                    Function fn = queue.poll();
                    Set<Function> callers = fn.getCallingFunctions(monitor);
                    if (callers.isEmpty()) tops.add(fn);
                    for (Function caller : callers) {
                        if (!parent.containsKey(caller)) {
                            parent.put(caller, fn);
                            queue.add(caller);
                        }
                    }
                }
                out.println("  functions above: " + parent.size() + ", without direct callers: " + tops.size());
                for (Function top : tops) {
                    StringBuilder chain = new StringBuilder();
                    for (Function f = top; f != null; f = parent.get(f)) {
                        if (chain.length() > 0) chain.append(" -> ");
                        chain.append(f.getEntryPoint());
                    }
                    out.println("  top " + top.getEntryPoint() + "  chain " + chain);
                    for (Reference ref : getReferencesTo(top.getEntryPoint())) {
                        if (ref.getReferenceType().isCall()) continue;
                        Address from = ref.getFromAddress();
                        Function user = getFunctionContaining(from);
                        Instruction insn = getInstructionAt(from);
                        out.printf("    ref from %s (%s) %s%s%n", from, ref.getReferenceType(),
                            user == null ? "data" : "in " + user.getEntryPoint(), insn == null ? "" : "  " + insn);
                    }
                    // Raw pointer words, in case the reference manager missed them.
                    Memory memory = currentProgram.getMemory();
                    byte[] needle = new byte[4];
                    long value = top.getEntryPoint().getOffset();
                    for (int i = 0; i < 4; i++) needle[i] = (byte) (value >>> (8 * i));
                    Address found = memory.findBytes(currentProgram.getMinAddress(), needle, null, true, monitor);
                    int hits = 0;
                    while (found != null && hits < 8) {
                        if (found.getOffset() % 4 == 0) {
                            Function user = getFunctionContaining(found);
                            out.printf("    pointer word at %s%s%n", found, user == null ? "" : " (inside " + user.getEntryPoint() + ")");
                            hits++;
                        }
                        found = memory.findBytes(found.add(1), needle, null, true, monitor);
                    }
                }
            }
        }
        println("Wrote " + args[0]);
    }
}
