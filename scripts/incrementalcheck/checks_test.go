package incrementalcheck

const ninja = `rule cc
  command = $cc -O2 -c $in -o $out
rule link
  command = $cc $in -o $out
build east.o: cc src/east.$ext
build north.o: cc src/north.$ext
build compass.o: cc src/compass.$ext
build east: link east.o compass.o
build north: link north.o compass.o
`

// The C and C++ examples share their shape: four programs and one library source.
func native(name, example, ext, compiler string) []check {
	base := check{
		copy:    example,
		edit:    [3]string{"src/east." + ext, `"east"`, `"edited"`},
		units:   printed(` -c .*?(\w+\.` + ext + `)\b`),
		want:    [4]string{"compass." + ext + " east." + ext + " north." + ext + " south." + ext + " west." + ext, "", "east." + ext, "east." + ext},
		command: "gcc",
		remote:  [4]string{"remote", "", "remote", "hit"},
	}
	programs := func(dir string, names ...string) (run [][]string) {
		for _, n := range names {
			run = append(run, []string{dir + n})
		}
		return run
	}
	makeCheck, ninjaCheck, cmake := base, base, base
	makeCheck.name = name + " with Make"
	makeCheck.tools = []string{"make", compiler}
	makeCheck.version = []string{"make", "--version"}
	makeCheck.build = []string{"make", "-j2"}
	makeCheck.outputs = []string{"build/*"}
	makeCheck.run = programs("build/", "east", "north", "south", "west")

	ninjaCheck.name = name + " with Ninja"
	ninjaCheck.tools = []string{"ninja", compiler}
	ninjaCheck.version = []string{"ninja", "--version"}
	ninjaCheck.files = map[string]string{"build.ninja": "cc = " + compiler + "\next = " + ext + "\n" + ninja}
	ninjaCheck.want[0] = "compass." + ext + " east." + ext + " north." + ext
	ninjaCheck.build = []string{"ninja", "-v", "-j2"}
	ninjaCheck.outputs = []string{"*.o", "east", "north"}
	ninjaCheck.run = programs("./", "east", "north")

	cmake.name = name + " with CMake"
	cmake.tools = []string{"cmake", "ninja", compiler}
	cmake.version = []string{"cmake", "--version"}
	cmake.setup = []string{"cmake", "-S", ".", "-B", "build", "-G", "Ninja"}
	cmake.build = []string{"cmake", "--build", "build", "-v", "-j2"}
	// CMake compiles the shared source once for each of the four programs.
	cmake.want[0] = "compass." + ext + " compass." + ext + " compass." + ext + " " + cmake.want[0]
	cmake.outputs = []string{"build/CMakeFiles/*.dir/src/*.o", "build/east", "build/north", "build/south", "build/west"}
	cmake.run = makeCheck.run
	return []check{makeCheck, ninjaCheck, cmake}
}

var goCheck = check{
	name:    "Go",
	tools:   []string{"go"},
	version: []string{"go", "version"},
	files: map[string]string{
		"go.mod":       "module fixture\n\ngo 1.27\n",
		"main.go":      "package main\n\nimport (\n\t\"fixture/middle\"\n\t\"fixture/other\"\n)\n\nfunc main() { println(middle.Value(), other.Value()) }\n",
		"middle/m.go":  "package middle\n\nimport \"fixture/leaf\"\n\nfunc Value() int { return leaf.Value }\n",
		"leaf/leaf.go": "package leaf\n\nconst Value = 41\n",
		"other/o.go":   "package other\n\n//go:noinline\nfunc Value() int { return 7 }\n",
	},
	edit:    [3]string{"leaf/leaf.go", "41", "42"},
	env:     []string{"GOENV=off", "GOFLAGS=", "GOTOOLCHAIN=local", "GOWORK=off", "GOPROXY=off", "CGO_ENABLED=0", "GOMAXPROCS=2", "GOCACHE=$ROOT/go-cache"},
	build:   []string{"go", "build", "-v", "-trimpath", "-o", "program", "."},
	units:   printed(`(?m)^(?:fixture/)?(fixture|leaf|middle|other)$`),
	want:    [4]string{"fixture leaf middle other", "", "fixture leaf middle", ""},
	command: "go compile",
	remote:  [4]string{"remote", "", "remote", ""},
	outputs: []string{"program"},
	run:     [][]string{{"./program"}},
}

var checks = append(append(native("C", "c", "c", "gcc"), native("C++", "cpp", "cpp", "g++")...), goCheck)
