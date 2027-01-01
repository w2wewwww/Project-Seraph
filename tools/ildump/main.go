// Command ildump disassembles il2cpp AOT methods and annotates call targets
// using the RVA table in Il2CppDumper's dump.cs. Byte source is either the
// on-disk PE or the live game process memory (this game's on-disk DLL is an
// encrypted stub; the running process has the real mapped image).
// Diagnostic helper for the HBR private-server research (seraph); read-only.
package main

import (
	"bufio"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/arch/x86/x86asm"
	"golang.org/x/sys/windows"
)

type method struct {
	class string
	sig   string
	rva   uint64
	va    uint64
}

type table struct {
	byRVA  map[uint64][]*method
	byName map[string][]*method
	base   uint64
	all    []*method
}

var (
	reClass = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|sealed|abstract|static|readonly|partial)\s+)*(?:class|struct|interface|enum)\s+([A-Za-z0-9_.<>+` + "`" + `]+)`)
	reRVA   = regexp.MustCompile(`// RVA: 0x([0-9A-Fa-f]+) Offset: 0x([0-9A-Fa-f]+) VA: 0x([0-9A-Fa-f]+)`)
)

func loadDump(path string) (*table, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	t := &table{byRVA: map[uint64][]*method{}, byName: map[string][]*method{}}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	class := ""
	pending := false
	var pendingRVA, pendingVA uint64
	first := true
	for sc.Scan() {
		line := sc.Text()
		if m := reClass.FindStringSubmatch(line); m != nil && !strings.Contains(line, "(") {
			class = m[1]
			continue
		}
		if rm := reRVA.FindStringSubmatch(line); rm != nil {
			rva, _ := strconv.ParseUint(rm[1], 16, 64)
			va, _ := strconv.ParseUint(rm[3], 16, 64)
			if first {
				t.base = va - rva
				first = false
			}
			pending = true
			pendingRVA, pendingVA = rva, va
			continue
		}
		if pending {
			s := strings.TrimSpace(line)
			if s == "" || strings.HasPrefix(s, "[") || strings.HasPrefix(s, "//") {
				continue
			}
			name := ""
			if i := strings.Index(s, "("); i >= 0 {
				before := s[:i]
				if j := strings.LastIndexAny(before, " \t"); j >= 0 {
					name = before[j+1:]
				} else {
					name = before
				}
			}
			if name != "" {
				mm := &method{class: class, sig: name, rva: pendingRVA, va: pendingVA}
				t.all = append(t.all, mm)
				t.byRVA[pendingRVA] = append(t.byRVA[pendingRVA], mm)
				key := strings.ToLower(class + "::" + name)
				t.byName[key] = append(t.byName[key], mm)
				t.byName[strings.ToLower(name)] = append(t.byName[strings.ToLower(name)], mm)
			}
			pending = false
		}
	}
	return t, sc.Err()
}

type section struct {
	name     string
	va, vsize uint64
	raw, rawsize uint64
}

type pe struct {
	imageBase uint64
	sections  []section
	data      []byte
}

func openPE(path string) (*pe, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p := &pe{data: data}
	peOff := binary.LittleEndian.Uint32(data[0x3C:])
	machine := binary.LittleEndian.Uint16(data[peOff+4:])
	if machine != 0x8664 {
		return nil, fmt.Errorf("not amd64 PE (machine %#x)", machine)
	}
	p.imageBase = binary.LittleEndian.Uint64(data[peOff+0x30:])
	nSect := binary.LittleEndian.Uint16(data[peOff+6:])
	optSize := binary.LittleEndian.Uint16(data[peOff+0x14:])
	sectOff := peOff + 0x18 + uint32(optSize)
	for i := 0; i < int(nSect); i++ {
		so := sectOff + uint32(i)*40
		if int(so)+40 > len(data) {
			break
		}
		name := strings.Trim(string(data[so:so+8]), "\x00")
		p.sections = append(p.sections, section{
			name:    name,
			vsize:   uint64(binary.LittleEndian.Uint32(data[so+8:])),
			va:      uint64(binary.LittleEndian.Uint32(data[so+12:])),
			rawsize: uint64(binary.LittleEndian.Uint32(data[so+16:])),
			raw:     uint64(binary.LittleEndian.Uint32(data[so+20:])),
		})
	}
	return p, nil
}

func (p *pe) rvaToFile(rva uint64) (uint64, *section, bool) {
	for i := range p.sections {
		s := &p.sections[i]
		span := s.vsize
		if s.rawsize > span {
			span = s.rawsize
		}
		if rva >= s.va && rva < s.va+span && rva-s.va < s.rawsize {
			return s.raw + (rva - s.va), s, true
		}
	}
	return 0, nil, false
}

// byteSrc abstracts the code byte source: on-disk PE or live process memory.
type byteSrc interface {
	readRVA(rva uint64, n int) []byte
	resolvePtr(ptr uint64) (uint64, bool)
	desc() string
}

type fileSrc struct{ p *pe }

func (f *fileSrc) readRVA(rva uint64, n int) []byte {
	off, _, ok := f.p.rvaToFile(rva)
	if !ok || int(off)+n > len(f.p.data) {
		return nil
	}
	return f.p.data[off : off+uint64(n)]
}
func (f *fileSrc) resolvePtr(ptr uint64) (uint64, bool) {
	if ptr < f.p.imageBase {
		return 0, false
	}
	return ptr - f.p.imageBase, true
}
func (f *fileSrc) desc() string { return "file" }

type procSrc struct {
	h       windows.Handle
	modBase uintptr
	size    uint64
}

func (m *procSrc) readRVA(rva uint64, n int) []byte {
	if n <= 0 {
		return nil
	}
	buf := make([]byte, n)
	var got uintptr
	err := windows.ReadProcessMemory(m.h, m.modBase+uintptr(rva), &buf[0], uintptr(n), &got)
	if err != nil || int(got) < n {
		return nil
	}
	return buf
}
func (m *procSrc) resolvePtr(ptr uint64) (uint64, bool) {
	if ptr < uint64(m.modBase) || ptr >= uint64(m.modBase)+m.size {
		return 0, false
	}
	return ptr - uint64(m.modBase), true
}
func (m *procSrc) desc() string {
	return fmt.Sprintf("process modBase=%#x size=%#x", m.modBase, m.size)
}

type PROCESS_BASIC_INFORMATION struct {
	ExitStatus                   uintptr
	PebBaseAddress               uintptr
	AffinityMask                 uintptr
	BasePriority                 uintptr
	UniqueProcessId              uintptr
	InheritedFromUniqueProcessId uintptr
}

// openProcess locates the module base by walking the target PEB loader list
// (CreateToolhelp32Snapshot is blocked by the game's protection, but
// OpenProcess+ReadProcessMemory with limited rights works).
func openProcess(pid uint32, modName string) (*procSrc, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		return nil, fmt.Errorf("openprocess: %w", err)
	}
	ntdll := windows.NewLazySystemDLL("ntdll.dll")
	ntq := ntdll.NewProc("NtQueryInformationProcess")
	var pbi PROCESS_BASIC_INFORMATION
	r, _, e := ntq.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&pbi)), unsafe.Sizeof(pbi), 0)
	if r != 0 {
		return nil, fmt.Errorf("NtQueryInformationProcess status=%#x %v", r, e)
	}
	peb := pbi.PebBaseAddress
	fmt.Fprintf(os.Stderr, "[dbg] pid=%d peb=%#x\n", pid, peb)
	// PEB.Ldr at +0x18 ; LDR_DATA_TABLE_ENTRY: InMemoryOrderLinks at +0x10,
	// DllBase +0x30, BaseDllName.Length +0x48, .Buffer +0x50.
	rd := func(addr uintptr, n int) []byte {
		buf := make([]byte, n)
		var got uintptr
		if err := windows.ReadProcessMemory(h, addr, &buf[0], uintptr(n), &got); err != nil || int(got) < n {
			return nil
		}
		return buf
	}
	u64 := func(b []byte, off int) uint64 { return binary.LittleEndian.Uint64(b[off:]) }
	ldrB := rd(peb+0x18, 8)
	if ldrB == nil {
		var dbgBuf [8]byte
		var dbgGot uintptr
		dbgErr := windows.ReadProcessMemory(h, peb+0x18, &dbgBuf[0], 8, &dbgGot)
		return nil, fmt.Errorf("read PEB.Ldr failed (err=%v got=%d peb=%#x)", dbgErr, dbgGot, peb)
	}
	ldr := uintptr(u64(ldrB, 0))
	headB := rd(ldr+0x20, 16)
	if headB == nil {
		return nil, fmt.Errorf("read Ldr.InMemoryOrderModuleList failed")
	}
	flink := uintptr(u64(headB, 0))
	var base uintptr
	var imgSize uint64 = 0x9000000
	walk := flink
	for i := 0; i < 4000 && walk != 0 && walk != flink; i++ {
		entry := walk - 0x10
		nameB := rd(entry+0x58, 0x10) // BaseDllName {Length u16; MaxLength u16; pad; Buffer}
		baseB := rd(entry+0x30, 0x10)
		if nameB == nil || baseB == nil {
			break
		}
		nlen := int(binary.LittleEndian.Uint16(nameB[0:]))
		nbuf := uintptr(u64(nameB, 8))
		mod := ""
		if nb := rd(nbuf, nlen); nb != nil {
			mod = strings.ToLower(utf16Bytes(nb))
		}
		if mod == strings.ToLower(modName) {
			base = uintptr(u64(baseB, 0))
			imgSize = uint64(binary.LittleEndian.Uint32(baseB[8:]))
			break
		}
		nextB := rd(walk, 8)
		if nextB == nil {
			break
		}
		walk = uintptr(u64(nextB, 0))
	}
	if base == 0 {
		return nil, fmt.Errorf("module %s not found via PEB walk (pass lowercase dll file name)", modName)
	}
	return &procSrc{h: h, modBase: base, size: imgSize}, nil
}

func utf16Bytes(b []byte) string {
	units := make([]uint16, len(b)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	return string(utf16.Decode(units))
}

func (t *table) label(rva uint64) string {
	ms := t.byRVA[rva]
	if len(ms) == 0 {
		return ""
	}
	var parts []string
	seen := map[string]bool{}
	for _, m := range ms {
		k := m.class + "::" + m.sig
		if !seen[k] {
			seen[k] = true
			parts = append(parts, k)
		}
		if len(parts) >= 4 {
			parts[len(parts)-1] += " …"
			break
		}
	}
	return strings.Join(parts, " | ")
}

func disasm(t *table, src byteSrc, fnRVA uint64, maxBytes int, stopRet bool) {
	data := src.readRVA(fnRVA, maxBytes)
	if data == nil {
		fmt.Printf("!! rva %#x unreadable (%s)\n", fnRVA, src.desc())
		return
	}
	pos := 0
	fmt.Printf("\n=== RVA %#x ===\n", fnRVA)
	for pos < len(data) {
		inst, err := x86asm.Decode(data[pos:], 64)
		if err != nil {
			fmt.Printf("%08x  .byte %02x (%v)\n", fnRVA+uint64(pos), data[pos], err)
			pos++
			continue
		}
		addr := fnRVA + uint64(pos)
		txt := inst.String()
		ann := ""
		switch a0 := inst.Args[0].(type) {
		case x86asm.Rel:
			if inst.Op == x86asm.CALL || inst.Op == x86asm.JMP ||
				strings.HasPrefix(inst.Op.String(), "J") {
				trva := uint64(int64(addr) + int64(inst.Len) + int64(a0))
				if lbl := t.label(trva); lbl != "" {
					ann = fmt.Sprintf("   ; -> %s [%#x]", lbl, trva)
				} else {
					ann = fmt.Sprintf("   ; -> %#x", trva)
				}
			}
		case x86asm.Mem:
			if a0.Base == x86asm.RIP {
				trva := uint64(int64(addr) + int64(inst.Len) + a0.Disp)
				ann = fmt.Sprintf("   ; rip-> %#x", trva)
				if lbl := t.label(trva); lbl != "" {
					ann += "  {" + lbl + "}"
				} else if b := src.readRVA(trva, 8); len(b) == 8 {
					ptr := binary.LittleEndian.Uint64(b)
					if prva, ok := src.resolvePtr(ptr); ok {
						if lbl := t.label(prva); lbl != "" {
							ann += fmt.Sprintf("  {*=%#x -> %s}", prva, lbl)
						} else {
							ann += fmt.Sprintf("  {*=%#x}", prva)
						}
					}
				}
			}
		}
		fmt.Printf("%08x  %-56s%s\n", addr, txt, ann)
		if stopRet && inst.Op == x86asm.RET {
			fmt.Printf("%08x  <<< ret\n", addr)
			return
		}
		pos += inst.Len
	}
}

func main() {
	dumpPath := flag.String("dump", `C:\Users\Silent\Documents\seraph\tools\il2cppdumper\dump_out\dump.cs`, "dump.cs path")
	dllPath := flag.String("dll", `E:\SteamLibrary\steamapps\common\HeavenBurnsRed\GameAssembly.dll`, "GameAssembly.dll path (file mode)")
	pid := flag.Uint("pid", 0, "game process pid for live-memory mode (0 = file mode)")
	mod := flag.String("mod", "GameAssembly.dll", "module name to locate in process")
	fns := flag.String("fn", "", "comma-separated Class::method or method names (substring match, lowercase ok)")
	rvas := flag.String("rva", "", "comma-separated RVAs (hex)")
	maxB := flag.Int("bytes", 0x1800, "max bytes per function")
	noRet := flag.Bool("no-ret-stop", false, "do not stop at first ret")
	list := flag.Bool("list", false, "just list matching RVAs and exit")
	sections := flag.Bool("sections", false, "print PE section table")
	flag.Parse()

	t, err := loadDump(*dumpPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "loadDump:", err)
		os.Exit(1)
	}
	var src byteSrc
	if *pid != 0 {
		m, err := openProcess(uint32(*pid), *mod)
		if err != nil {
			fmt.Fprintln(os.Stderr, "openProcess:", err)
			os.Exit(1)
		}
		src = m
	} else {
		p, err := openPE(*dllPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "openPE:", err)
			os.Exit(1)
		}
		if *sections {
			fmt.Printf("imageBase=%#x\n", p.imageBase)
			for i := range p.sections {
				s := &p.sections[i]
				fmt.Printf("  sect %-8s va=%#x vsize=%#x raw=%#x rawsize=%#x\n", s.name, s.va, s.vsize, s.raw, s.rawsize)
			}
		}
		src = &fileSrc{p: p}
	}
	fmt.Printf("dump.cs methods=%d  src=%s  dumpVABase=%#x\n", len(t.all), src.desc(), t.base)

	targets := map[uint64]string{}
	add := func(rva uint64, why string) { targets[rva] = why }
	for _, r := range strings.Split(*rvas, ",") {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		v, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimPrefix(r, "0x"), "0X"), 16, 64)
		if err != nil {
			fmt.Fprintln(os.Stderr, "bad rva", r)
			os.Exit(1)
		}
		add(v, "rva "+r)
	}
	needles := []string{}
	for _, f := range strings.Split(*fns, ",") {
		f = strings.TrimSpace(f)
		if f != "" {
			needles = append(needles, strings.ToLower(f))
		}
	}
	if len(needles) > 0 {
		for _, m := range t.all {
			full := strings.ToLower(m.class + "::" + m.sig)
			for _, n := range needles {
				if strings.Contains(full, n) {
					add(m.rva, full)
					break
				}
			}
		}
	}
	if len(targets) == 0 {
		fmt.Println("no targets")
		os.Exit(1)
	}
	ordered := make([]uint64, 0, len(targets))
	for r := range targets {
		ordered = append(ordered, r)
	}
	for i := 1; i < len(ordered); i++ {
		for j := i; j > 0 && ordered[j] < ordered[j-1]; j-- {
			ordered[j], ordered[j-1] = ordered[j-1], ordered[j]
		}
	}
	if *list {
		for _, r := range ordered {
			fmt.Printf("%#x  %s\n", r, targets[r])
		}
		return
	}
	for _, r := range ordered {
		fmt.Printf("\n########## %s ##########", targets[r])
		disasm(t, src, r, *maxB, !*noRet)
	}
}
