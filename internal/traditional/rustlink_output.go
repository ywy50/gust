package traditional

import (
	"context"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"gust/internal/linker"
)

// Stage beside the destination. Never replace a previously linked program
// with a candidate that still needs an ABI check or an original-command retry.
func runRustCandidate(ctx context.Context, driver string, args []string, opts linker.Options) (int, bool) {
	i := slices.Index(args, "-o") + 1 // rustLinkArgs guarantees exactly one output
	out := args[i]
	if st, err := os.Lstat(out); !os.IsNotExist(err) && (err != nil || !st.Mode().IsRegular()) {
		opts.Report(driver, "default", "unsupported Rust output path")
		return 0, false
	}
	dir, err := os.MkdirTemp(filepath.Dir(out), ".gust-link-")
	if err != nil {
		opts.Report(driver, "default", "cannot stage Rust link")
		return 0, false
	}
	defer os.RemoveAll(dir)
	staged := filepath.Join(dir, filepath.Base(out))
	args[i] = staged
	opts.Verify = func(string) error {
		return publishRustOutput(ctx, staged, out)
	}
	return linker.Run(ctx, driver, args, opts)
}

func publishRustOutput(ctx context.Context, staged, out string) error {
	if err := verifyRustOutput(staged); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(staged, out); err != nil {
		return fmt.Errorf("cannot publish Rust link: %w", err)
	}
	return nil
}

func verifyRustOutput(path string) error {
	f, err := elf.Open(path)
	if err != nil {
		return errors.New("cannot read linked ELF")
	}
	defer f.Close()
	if f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB || f.Machine != elf.EM_X86_64 ||
		(f.Type != elf.ET_DYN && f.Type != elf.ET_EXEC) {
		return errors.New("unexpected Rust link target")
	}
	symbols, err := f.DynamicSymbols()
	if err != nil {
		return errors.New("cannot verify dynamic symbols")
	}
	needs, err := f.DynamicVersionNeeds()
	if err != nil || len(needs) == 0 {
		return errors.New("cannot verify library versions")
	}
	return checkRustVersions(f.Sections, symbols, needs)
}

// A linker can discard code and still require its library version at load
// time. A relaxed x86 TLS call can legitimately lose its relocation.
func checkRustVersions(sections []*elf.Section, symbols []elf.Symbol, needs []elf.DynamicVersionNeed) error {
	type version struct{ library, name string }
	strong := make(map[version]bool)
	for _, sym := range symbols {
		if sym.Name == "__tls_get_addr" && sym.Library == "ld-linux-x86-64.so.2" && sym.Version == "GLIBC_2.3" {
			strong[version{sym.Library, sym.Version}] = true
		}
	}
	var buf [24 * 1024]byte
	for _, s := range sections {
		if s.Type != elf.SHT_RELA || s.Flags&elf.SHF_ALLOC == 0 {
			continue
		}
		if int(s.Link) >= len(sections) || sections[s.Link].Type != elf.SHT_DYNSYM ||
			s.Entsize != 24 || s.Size%24 != 0 || s.ReaderAt == nil {
			return errors.New("unexpected dynamic relocations")
		}
		for off := uint64(0); off < s.Size; {
			block := buf[:min(uint64(len(buf)), s.Size-off)]
			if _, err := s.ReadAt(block, int64(off)); err != nil {
				return errors.New("cannot read dynamic relocations")
			}
			off += uint64(len(block))
			for len(block) > 0 {
				index := binary.LittleEndian.Uint32(block[12:16])
				block = block[24:]
				if index == 0 {
					continue
				}
				if int(index) > len(symbols) {
					return errors.New("invalid dynamic symbol index")
				}
				sym := symbols[index-1] // Go omits the ELF null symbol.
				key := version{sym.Library, sym.Version}
				strong[key] = strong[key] || elf.ST_BIND(sym.Info) != elf.STB_WEAK
			}
		}
	}
	for _, lib := range needs {
		for _, dep := range lib.Needs {
			required, used := strong[version{lib.Name, dep.Dep}]
			if !used {
				return errors.New("unused library version requirement")
			}
			if !required && dep.Flags&elf.VER_FLG_WEAK == 0 {
				return errors.New("strong library version for weak references")
			}
		}
	}
	return nil
}
