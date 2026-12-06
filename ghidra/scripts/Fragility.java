// Looks for ways the lockstep simulation can depend on state that differs
// between machines.
//
// Usage: Fragility.java OUTPUT.txt WORLDMAP.tsv
// WORLDMAP.tsv is the output of MapCalls.java; its address column defines the
// simulation. The report has four sections:
//   rng      every call that steps a generator, the state it passes, and
//            whether the caller is in the simulation
//   escape   functions that draw from the synced generator and are reachable
//            from a root without passing through the simulation
//   async    syscall wrappers that register interrupt handlers, threads or
//            alarms, the callbacks they register, and what those reach
//   shared   simulation reads of memory that async code writes, of hardware
//            registers, and of the COP0 cycle counter
// @category Research

import java.io.BufferedReader;
import java.io.FileReader;
import java.io.PrintWriter;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;

import ghidra.app.plugin.core.analysis.ConstantPropagationContextEvaluator;
import ghidra.app.script.GhidraScript;
import ghidra.program.model.address.Address;
import ghidra.program.model.lang.Register;
import ghidra.program.model.listing.Function;
import ghidra.program.model.listing.Instruction;
import ghidra.program.model.listing.InstructionIterator;
import ghidra.program.model.mem.MemoryAccessException;
import ghidra.program.model.symbol.Reference;
import ghidra.program.util.SymbolicPropogator;

public class Fragility extends GhidraScript {
    private static final long RNG_STEP = 0x004c6bf8L, RNG_FLOAT = 0x004c6c60L;
    private static final long SYNCED = 0x0099d4b8L;

    private final Set<Long> sim = new HashSet<>();
    private final Map<Function, SymbolicPropogator> props = new HashMap<>();

    @Override
    protected void run() throws Exception {
        String[] args = getScriptArgs();
        try (BufferedReader in = new BufferedReader(new FileReader(args[1]))) {
            in.readLine();
            for (String line; (line = in.readLine()) != null;) {
                String[] cols = line.split("\t");
                sim.add(Long.decode(cols[2]));
            }
        }
        try (PrintWriter out = new PrintWriter(args[0])) {
            Map<Function, String> drawers = rngSection(out);
            escapeSection(out, drawers);
            Set<Function> async = asyncSection(out);
            sharedSection(out, async);
        }
        println("Wrote " + args[0]);
    }

    private boolean inSim(Function f) {
        return f != null && sim.contains(f.getEntryPoint().getOffset());
    }

    private String name(Function f) {
        return f == null ? "?" : String.format("0x%08x%s", f.getEntryPoint().getOffset(), inSim(f) ? "*" : "");
    }

    private SymbolicPropogator prop(Function f) throws Exception {
        SymbolicPropogator p = props.get(f);
        if (p == null) {
            p = new SymbolicPropogator(currentProgram);
            p.flowConstants(f.getEntryPoint(), f.getBody(), new ConstantPropagationContextEvaluator(monitor, true), false, monitor);
            props.put(f, p);
        }
        return p;
    }

    // Value of a register just before the call at site executes, including
    // the delay slot. Returns null when unknown and -1 when it is the
    // function's own incoming argument.
    private Long regAt(Function f, Address site, String reg) throws Exception {
        Register r = currentProgram.getRegister(reg);
        Instruction call = getInstructionAt(site);
        Address after = call.getFallThrough();
        if (after == null) after = site.add(8);
        SymbolicPropogator.Value v = prop(f).getRegisterValue(after, r);
        if (v == null) v = prop(f).getRegisterValue(site, r);
        if (v == null) return null;
        if (v.isRegisterRelativeValue()) {
            return v.getRelativeRegister().getName().equals(reg) && v.getValue() == 0 ? -1L : null;
        }
        return v.getValue() & 0xffffffffL;
    }

    private List<Address> callSites(long target) {
        List<Address> sites = new ArrayList<>();
        for (Reference ref : getReferencesTo(toAddr(target))) {
            if (ref.getReferenceType().isCall()) sites.add(ref.getFromAddress());
        }
        return sites;
    }

    // Returns functions that draw from the synced state, with the call sites.
    private Map<Function, String> rngSection(PrintWriter out) throws Exception {
        out.println("== rng: call site, caller (* = in simulation), state");
        // Wrappers pass their own a0 through; resolve those at their callers.
        ArrayDeque<Long> targets = new ArrayDeque<>();
        Set<Long> seen = new HashSet<>();
        targets.add(RNG_STEP);
        targets.add(RNG_FLOAT);
        Map<Function, String> drawers = new LinkedHashMap<>();
        TreeMap<Long, String> rows = new TreeMap<>();
        while (!targets.isEmpty()) {
            long target = targets.poll();
            if (!seen.add(target)) continue;
            for (Address site : callSites(target)) {
                Function f = getFunctionContaining(site);
                if (f == null) continue;
                long entry = f.getEntryPoint().getOffset();
                if (entry == RNG_FLOAT || entry == RNG_STEP) continue;
                Long a0 = regAt(f, site, "a0");
                String state;
                if (a0 == null) state = "unknown";
                else if (a0 == -1) {
                    state = "passed in (wrapper)";
                    targets.add(entry);
                } else state = String.format("0x%08x%s", a0, a0 == SYNCED ? " synced" : "");
                rows.put(site.getOffset(), String.format("0x%08x  %-12s via 0x%08x  %s", site.getOffset(), name(f), target, state));
                if (a0 != null && a0 == SYNCED) drawers.merge(f, String.format("0x%08x", site.getOffset()), (x, y) -> x + "," + y);
            }
        }
        rows.values().forEach(out::println);
        out.println();
        return drawers;
    }

    private void escapeSection(PrintWriter out, Map<Function, String> drawers) throws Exception {
        out.println("== escape: synced drawers reachable from roots outside the simulation");
        out.println("   (walks callers upward, never through a simulation function)");
        int count = 0;
        for (Map.Entry<Function, String> e : drawers.entrySet()) {
            Function drawer = e.getKey();
            Map<Function, Function> parent = new LinkedHashMap<>();
            ArrayDeque<Function> queue = new ArrayDeque<>();
            Set<Function> roots = new LinkedHashSet<>();
            parent.put(drawer, null);
            queue.add(drawer);
            while (!queue.isEmpty() && parent.size() < 3000) {
                Function f = queue.poll();
                Set<Function> callers = f.getCallingFunctions(monitor);
                // A function without direct callers is a root: a thread or
                // callback entry, a pointer-table target or the main loop.
                // Simulation roots do not count.
                if (callers.isEmpty() && !inSim(f)) roots.add(f);
                for (Function c : callers) {
                    if (inSim(c) || parent.containsKey(c)) continue;
                    parent.put(c, f);
                    queue.add(c);
                }
            }
            if (roots.isEmpty()) continue;
            count++;
            out.printf("%s draws at %s%n", name(drawer), e.getValue());
            for (Function r : roots) {
                StringBuilder chain = new StringBuilder();
                for (Function f = r; f != null; f = parent.get(f)) {
                    if (chain.length() > 0) chain.append(" -> ");
                    chain.append(name(f));
                }
                out.printf("   root %s  %s%n", name(r), chain);
            }
        }
        out.println("   " + count + " of " + drawers.size() + " synced drawers escape");
        out.println();
    }

    // Finds wrappers of the form "li v1,N; syscall".
    private Map<Integer, List<Function>> syscallWrappers() throws MemoryAccessException {
        Map<Integer, List<Function>> wrappers = new TreeMap<>();
        InstructionIterator it = currentProgram.getListing().getInstructions(true);
        while (it.hasNext()) {
            Instruction insn = it.next();
            int word = currentProgram.getMemory().getInt(insn.getAddress());
            if ((word & 0xfc00003f) != 0x0000000c) continue; // syscall
            Instruction prev = insn.getPrevious();
            if (prev == null) continue;
            int p = currentProgram.getMemory().getInt(prev.getAddress());
            // addiu v1,zero,imm
            if ((p & 0xffff0000) != 0x24030000) continue;
            int number = (short) (p & 0xffff);
            Function f = getFunctionContaining(insn.getAddress());
            if (f != null) wrappers.computeIfAbsent(number, k -> new ArrayList<>()).add(f);
        }
        return wrappers;
    }

    private Set<Function> asyncSection(PrintWriter out) throws Exception {
        out.println("== async: syscall wrappers and registered callbacks");
        // EE kernel calls that register code to run outside the main thread.
        Map<Integer, String> interesting = new TreeMap<>();
        interesting.put(0x10, "AddIntcHandler");
        interesting.put(0x12, "AddDmacHandler");
        interesting.put(0x20, "CreateThread");
        interesting.put(0xfe, "SetAlarm");
        interesting.put(-0x10, "AddIntcHandler2");
        Map<Integer, List<Function>> wrappers = syscallWrappers();
        for (Map.Entry<Integer, List<Function>> w : wrappers.entrySet()) {
            StringBuilder names = new StringBuilder();
            for (Function f : w.getValue()) names.append(' ').append(name(f));
            out.printf("syscall %4d (0x%x)%s%n", w.getKey(), w.getKey() & 0xffff, names);
        }
        Set<Function> callbacks = new LinkedHashSet<>();
        for (Map.Entry<Integer, List<Function>> w : wrappers.entrySet()) {
            String label = interesting.get(w.getKey());
            if (label == null) continue;
            for (Function wrapper : w.getValue()) {
                for (Address site : callSites(wrapper.getEntryPoint().getOffset())) {
                    Function caller = getFunctionContaining(site);
                    if (caller == null) continue;
                    // Any function address the caller loads is a candidate
                    // callback (handlers in a1, thread entries in a struct).
                    Set<Function> found = new LinkedHashSet<>();
                    InstructionIterator it = currentProgram.getListing().getInstructions(caller.getBody(), true);
                    while (it.hasNext()) {
                        for (Reference ref : it.next().getReferencesFrom()) {
                            if (ref.getReferenceType().isCall() || ref.getReferenceType().isJump()) continue;
                            Function target = getFunctionAt(ref.getToAddress());
                            if (target != null) found.add(target);
                        }
                    }
                    Long a1 = regAt(caller, site, "a1");
                    if (a1 != null && a1 > 0) {
                        Function h = getFunctionAt(toAddr(a1));
                        if (h != null) found.add(h);
                    }
                    StringBuilder names = new StringBuilder();
                    for (Function f : found) names.append(' ').append(name(f));
                    out.printf("%s called at 0x%08x in %s; callbacks:%s%n", label, site.getOffset(), name(caller), names);
                    callbacks.addAll(found);
                }
            }
        }
        // Everything those callbacks reach through direct calls.
        Set<Function> reach = new LinkedHashSet<>();
        ArrayDeque<Function> queue = new ArrayDeque<>(callbacks);
        while (!queue.isEmpty()) {
            Function f = queue.poll();
            if (!reach.add(f)) continue;
            for (Function c : f.getCalledFunctions(monitor)) {
                if (c.getEntryPoint().getOffset() == RNG_STEP || c.getEntryPoint().getOffset() == RNG_FLOAT) {
                    out.printf("   async path %s calls the RNG directly%n", name(f));
                }
                queue.add(c);
            }
        }
        int overlap = 0;
        for (Function f : reach) if (inSim(f)) overlap++;
        out.printf("callbacks %d, reaching %d functions, %d of them also in the simulation%n%n", callbacks.size(), reach.size(), overlap);
        return reach;
    }

    private void sharedSection(PrintWriter out, Set<Function> async) throws Exception {
        out.println("== shared: simulation reads of async-written memory, hardware and timers");
        Map<Long, Set<String>> asyncWrites = new TreeMap<>();
        for (Function f : async) {
            if (inSim(f)) continue;
            InstructionIterator it = currentProgram.getListing().getInstructions(f.getBody(), true);
            while (it.hasNext()) {
                Instruction insn = it.next();
                for (Reference ref : insn.getReferencesFrom()) {
                    if (ref.getReferenceType().isWrite() && ref.getToAddress().isMemoryAddress()) {
                        asyncWrites.computeIfAbsent(ref.getToAddress().getOffset(), k -> new TreeSet<>()).add(name(f));
                    }
                }
            }
        }
        out.println("async code writes " + asyncWrites.size() + " distinct addresses");
        Map<String, Set<String>> hits = new TreeMap<>();
        for (Function f : currentProgram.getFunctionManager().getFunctions(true)) {
            if (!inSim(f)) continue;
            InstructionIterator it = currentProgram.getListing().getInstructions(f.getBody(), true);
            while (it.hasNext()) {
                Instruction insn = it.next();
                int word;
                try {
                    word = currentProgram.getMemory().getInt(insn.getAddress());
                } catch (MemoryAccessException e) {
                    continue;
                }
                // mfc0 rt,Count
                if ((word & 0xffe0ffff) == 0x40004800) {
                    hits.computeIfAbsent("COP0 Count", k -> new TreeSet<>()).add(String.format("0x%08x in %s", insn.getAddress().getOffset(), name(f)));
                }
                for (Reference ref : insn.getReferencesFrom()) {
                    if (!ref.getReferenceType().isRead() || !ref.getToAddress().isMemoryAddress()) continue;
                    long a = ref.getToAddress().getOffset();
                    String key = null;
                    if (a >= 0x10000000L && a < 0x14000000L) key = String.format("hardware 0x%08x", a);
                    else if (asyncWrites.containsKey(a)) key = String.format("0x%08x written by %s", a, String.join(" ", asyncWrites.get(a)));
                    if (key != null) hits.computeIfAbsent(key, k -> new TreeSet<>()).add(String.format("0x%08x in %s", insn.getAddress().getOffset(), name(f)));
                }
            }
        }
        for (Map.Entry<String, Set<String>> h : hits.entrySet()) {
            out.println(h.getKey());
            int n = 0;
            for (String s : h.getValue()) {
                if (n++ == 12) {
                    out.println("   ... " + (h.getValue().size() - 12) + " more");
                    break;
                }
                out.println("   read at " + s);
            }
        }
    }
}
