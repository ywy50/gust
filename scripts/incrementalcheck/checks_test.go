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

// Gradle, Maven and sbt keep downloaded plugins in $DOWNLOADS, never in the
// user's home. Project state and outputs belong to one copy of the project.
var jvm = []string{"GRADLE_USER_HOME=$DOWNLOADS/gradle", "COURSIER_CACHE=$DOWNLOADS/coursier",
	"JAVA_TOOL_OPTIONS=-Duser.home=$DOWNLOADS -XX:ActiveProcessorCount=2 -Djava.awt.headless=true"}

var gradle = []string{"gradle", "--no-daemon", "--max-workers=2", "--console=plain"}

var javaCheck = check{
	name:    "Java with Gradle",
	tools:   []string{"gradle", "java"},
	version: []string{"gradle", "--version"},
	files: map[string]string{
		"settings.gradle":           "rootProject.name = 'fixture'\n",
		"build.gradle":              "plugins { id 'java' }\ntasks.withType(JavaCompile).configureEach {\n    options.release = 17\n    options.verbose = true\n}\n",
		"src/main/java/Leaf.java":   "class Leaf { static int value() { return 41; } }\n",
		"src/main/java/Middle.java": "class Middle { static int value() { return Leaf.value(); } }\n",
		"src/main/java/Other.java":  "class Other { static int value() { return 7; } }\n",
		"src/main/java/Main.java":   "class Main { public static void main(String[] a) { System.out.println(Middle.value() + Other.value()); } }\n",
	},
	edit:    [3]string{"src/main/java/Leaf.java", "41", "42"},
	env:     jvm,
	build:   append(gradle, "compileJava"),
	units:   printed(`\[wrote .*/(\w+)\.class\]`),
	want:    [4]string{"Leaf Main Middle Other", "", "Leaf Middle", "Leaf Middle"},
	handoff: "pass gradle",
	outputs: []string{"build/classes/java/main/*.class"},
	run:     [][]string{{"java", "-cp", "build/classes/java/main", "Main"}},
}

func module(name, dependency string) string {
	if dependency != "" {
		dependency = "<dependencies><dependency><groupId>fixture</groupId><artifactId>" + dependency + "</artifactId><version>1</version></dependency></dependencies>"
	}
	return "<project xmlns=\"http://maven.apache.org/POM/4.0.0\"><modelVersion>4.0.0</modelVersion>" +
		"<parent><groupId>fixture</groupId><artifactId>fixture</artifactId><version>1</version></parent>" +
		"<artifactId>" + name + "</artifactId>" + dependency + "</project>\n"
}

var mavenCheck = check{
	name:    "Java with Maven",
	tools:   []string{"mvn", "java"},
	version: []string{"mvn", "--version"},
	files: map[string]string{
		"pom.xml": "<project xmlns=\"http://maven.apache.org/POM/4.0.0\"><modelVersion>4.0.0</modelVersion>" +
			"<groupId>fixture</groupId><artifactId>fixture</artifactId><version>1</version><packaging>pom</packaging>" +
			"<modules><module>leaf</module><module>middle</module><module>other</module></modules>" +
			"<properties><maven.compiler.release>17</maven.compiler.release><project.build.sourceEncoding>UTF-8</project.build.sourceEncoding></properties></project>\n",
		"leaf/pom.xml":                     module("leaf", ""),
		"middle/pom.xml":                   module("middle", "leaf"),
		"other/pom.xml":                    module("other", ""),
		"leaf/src/main/java/Leaf.java":     "public class Leaf { public static int value() { return 41; } }\n",
		"middle/src/main/java/Middle.java": "public class Middle { public static void main(String[] a) { System.out.println(Leaf.value()); } }\n",
		"other/src/main/java/Other.java":   "public class Other { }\n",
	},
	edit:    [3]string{"leaf/src/main/java/Leaf.java", "41", "42"},
	env:     jvm,
	build:   []string{"mvn", "-B", "-ntp", "compile"},
	units:   printed(`@ (\w+) ---\n\[INFO\] Recompiling the module`),
	want:    [4]string{"leaf middle other", "", "leaf middle", "leaf middle"},
	handoff: "pass mvn",
	outputs: []string{"*/target/classes/*.class"},
	run:     [][]string{{"java", "-cp", "leaf/target/classes:middle/target/classes", "Middle"}},
}

var kotlinCheck = check{
	name:    "Kotlin with Gradle",
	tools:   []string{"gradle", "java"},
	version: []string{"gradle", "--version"},
	files: map[string]string{
		"settings.gradle": "rootProject.name = 'fixture'\n",
		// The compiler runs inside Gradle, so no Kotlin daemon stays behind.
		"gradle.properties": "kotlin.compiler.execution.strategy=in-process\n",
		"build.gradle": "plugins { id 'org.jetbrains.kotlin.jvm' version '2.5.0' }\nrepositories { mavenCentral() }\n" +
			"kotlin { compilerOptions { jvmTarget = org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17 } }\n" +
			"tasks.withType(JavaCompile).configureEach { options.release = 17 }\n",
		"src/main/kotlin/Leaf.kt":   "object Leaf { const val VALUE = 41 }\n",
		"src/main/kotlin/Middle.kt": "object Middle { fun value() = Leaf.VALUE }\n",
		"src/main/kotlin/Other.kt":  "object Other { fun value() = 7 }\n",
		"src/main/kotlin/Main.kt":   "fun main() { println(Middle.value() + Other.value()) }\n",
	},
	edit:    [3]string{"src/main/kotlin/Leaf.kt", "41", "42"},
	env:     jvm,
	build:   append(gradle, "compileKotlin"),
	written: "build/classes/kotlin/main/*.class",
	want:    [4]string{"Leaf Main Middle Other", "", "Leaf Middle", "Leaf Middle"},
	handoff: "pass gradle",
	outputs: []string{"build/classes/kotlin/main/*.class"},
	run:     [][]string{{"java", "-cp", "build/classes/kotlin/main", "MainKt"}},
}

var scalaCheck = check{
	name:    "Scala with sbt",
	tools:   []string{"sbt", "java"},
	version: []string{"sbt", "--script-version"},
	files: map[string]string{
		"project/build.properties":    "sbt.version=1.13.2\n",
		"build.sbt":                   "scalaVersion := \"2.13.18\"\n",
		"src/main/scala/Leaf.scala":   "object Leaf { final val Value = 41 }\n",
		"src/main/scala/Middle.scala": "object Middle { def value: Int = Leaf.Value }\n",
		"src/main/scala/Other.scala":  "object Other { def value: Int = 7 }\n",
		"src/main/scala/Main.scala":   "object Main { def main(a: Array[String]): Unit = System.out.println(Middle.value + Other.value) }\n",
	},
	edit:    [3]string{"src/main/scala/Leaf.scala", "41", "42"},
	env:     append(jvm, "SBT_OPTS=-Dsbt.log.noformat=true -Dsbt.task.cpus=2"),
	build:   []string{"sbt", "--batch", "compile"},
	written: "target/scala-2.13/classes/*.class",
	want:    [4]string{"Leaf Main Middle Other", "", "Leaf Middle", "Leaf Middle"},
	handoff: "pass sbt",
	outputs: []string{"target/scala-2.13/classes/*.class"},
	run:     [][]string{{"java", "-cp", "target/scala-2.13/classes", "Main"}},
}

func csproj(properties string, references ...string) string {
	text := "<Project Sdk=\"Microsoft.NET.Sdk\"><PropertyGroup><TargetFramework>net$(NETCoreAppMaximumVersion)</TargetFramework>" + properties + "</PropertyGroup><ItemGroup>"
	for _, r := range references {
		text += "<ProjectReference Include=\"../" + r + "/" + r + ".csproj\" />"
	}
	return text + "</ItemGroup></Project>\n"
}

var csharpCheck = check{
	name:    "C# with dotnet",
	tools:   []string{"dotnet"},
	version: []string{"dotnet", "--version"},
	files: map[string]string{
		"NuGet.Config":         "<configuration><packageSources><clear /></packageSources></configuration>\n",
		"Leaf/Leaf.csproj":     csproj(""),
		"Middle/Middle.csproj": csproj("", "Leaf"),
		"Other/Other.csproj":   csproj(""),
		"Main/Main.csproj":     csproj("<OutputType>Exe</OutputType>", "Middle", "Other"),
		"Leaf/Leaf.cs":         "public static class Leaf { public const int Value = 41; }\n",
		"Middle/Middle.cs":     "public static class Middle { public static int Value() => Leaf.Value; }\n",
		"Other/Other.cs":       "public static class Other { public static int Value() => 7; }\n",
		"Main/Main.cs":         "System.Console.WriteLine(Middle.Value() + Other.Value());\n",
	},
	edit: [3]string{"Leaf/Leaf.cs", "41", "42"},
	env: []string{"DOTNET_CLI_HOME=$ROOT/home", "NUGET_PACKAGES=$ROOT/nuget", "DOTNET_CLI_TELEMETRY_OPTOUT=1", "DOTNET_NOLOGO=1",
		"DOTNET_CLI_USE_MSBUILD_SERVER=0", "DOTNET_CLI_UI_LANGUAGE=en-US", "MSBUILDDISABLENODEREUSE=1", "DOTNET_PROCESSOR_COUNT=2"},
	build:   []string{"dotnet", "build", "Main/Main.csproj", "-nologo", "-m:1", "-nr:false", "-v:n", "-p:UseSharedCompilation=false", "-p:NuGetAudit=false"},
	units:   printed(` /out:obj/\S+/(\w+)\.dll`),
	want:    [4]string{"Leaf Main Middle Other", "", "Leaf Main Middle", "Leaf Main Middle"},
	handoff: "local dotnet",
	outputs: []string{"Main/bin/Debug/*/*.dll", "Main/bin/Debug/*/*.pdb"},
	run:     [][]string{{"dotnet", "run", "--no-build", "--project", "Main"}},
}

var swiftCheck = check{
	name:    "Swift with SwiftPM",
	tools:   []string{"swift"},
	version: []string{"swift", "--version"},
	files: map[string]string{
		"Package.swift":                "// swift-tools-version: 6.0\nimport PackageDescription\nlet package = Package(name: \"Fixture\", targets: [.executableTarget(name: \"Fixture\")])\n",
		"Sources/Fixture/Leaf.swift":   "enum Leaf { static func value() -> Int { 41 } }\n",
		"Sources/Fixture/Middle.swift": "enum Middle { static func value() -> Int { Leaf.value() } }\n",
		"Sources/Fixture/Other.swift":  "enum Other { static func value() -> Int { 7 } }\n",
		"Sources/Fixture/main.swift":   "print(Middle.value() + Other.value())\n",
	},
	edit:    [3]string{"Sources/Fixture/Leaf.swift", "41", "42"},
	env:     []string{"XDG_CACHE_HOME=$ROOT/home/cache"},
	build:   []string{"swift", "build", "-v", "-j", "2", "-debug-info-format", "none"},
	units:   printed(`(?m)^Compiling (\w+\.swift)$`),
	want:    [4]string{"Leaf.swift Middle.swift Other.swift main.swift", "", "Leaf.swift", "Leaf.swift"},
	handoff: "pass swift",
	outputs: []string{".build/debug/Fixture"},
	run:     [][]string{{".build/debug/Fixture"}},
}

// The compiler warns about $$syscall outside this module, and Gust never caches
// a compile that printed a warning.
const c3Main = `module fixture;
import leaf;

fn int main()
{
    String text = leaf::text();
    @syscall(1, 1, (uptr)text.ptr, (uptr)text.len);
    return 0;
}

fn void _start() @export("_start")
{
    @syscall(60, (uptr)main());
}

module std::core::builtin;

macro uptr @syscall(...) @builtin
{
    return $$syscall(...$vaarg);
}
`

const c3Leaf = `module leaf;

fn String text()
{
    return "first\n";
}
`

// c3c has no incremental build. It compiles the whole program on every call,
// so only Gust's trace shows whether a compile was replaced by a hit.
var c3Check = check{
	name:    "C3 program",
	tools:   []string{"c3c"},
	version: []string{"c3c", "--version"},
	files: map[string]string{
		"main.c3": c3Main,
		"leaf.c3": c3Leaf,
		"project.json": `{"langrev": "1", "version": "0.1.0", "sources": ["./**"], "output": ".", "target": "linux-x64",
"targets": {"fixture": {"type": "executable"}}, "cpu": "generic", "link-libc": false, "memory-env": "small", "opt": "Os",
"reloc": "none", "single-module": true, "strip-unused": true, "linker": "builtin", "use-stdlib": false}
`,
	},
	edit:    [3]string{"leaf.c3", "first", "second"},
	build:   []string{"c3c", "build"},
	units:   printed(`linked to executable '(?:\./)?(\w+)'`),
	want:    [4]string{"fixture", "fixture", "fixture", "fixture"},
	command: "c3c",
	local:   [4]string{"local", "hit", "local", "hit"},
	outputs: []string{"fixture"},
	run:     [][]string{{"./fixture"}},
}

var c3Object = check{
	name:    "C3 object",
	tools:   []string{"c3c", "ld"},
	version: []string{"c3c", "--version"},
	files:   map[string]string{"main.c3": c3Main, "leaf.c3": c3Leaf},
	edit:    c3Check.edit,
	build: []string{"c3c", "compile-only", "main.c3", "leaf.c3", "--use-stdlib=no", "--single-module=yes", "-g0", "--threads", "1",
		"--x86cpu=baseline", "--linux-libc=gnu", "-o", "fixture.o"},
	units:   printed(`Object file '(?:\./)?(\w+\.o)' created`),
	want:    [4]string{"fixture.o", "fixture.o", "fixture.o", "fixture.o"},
	command: "c3c",
	local:   [4]string{"local", "hit", "local", "hit"},
	remote:  [4]string{"remote", "hit", "remote", "hit"},
	outputs: []string{"fixture.o"},
	run:     [][]string{{"ld", "-o", "$ROOT/linked", "fixture.o"}, {"$ROOT/linked"}},
}

// Hare rebuilds the main module when its directory changes, so the program is
// written elsewhere.
var hareCheck = check{
	name:    "Hare",
	tools:   []string{"hare", "harec", "qbe"},
	version: []string{"hare", "version"},
	files: map[string]string{
		"leaf/leaf.ha":     "export def VALUE: u8 = 'A';\n",
		"middle/middle.ha": "use leaf;\nexport fn value() u8 = leaf::VALUE;\n",
		"other/other.ha":   "export fn value() u8 = '\\n';\n",
		"main.ha":          "use middle;\nuse other;\nuse sys;\nexport fn main() void = {\n\tlet text: [2]u8 = [middle::value(), other::value()];\n\tsys::write(1, &text, 2)!;\n};\n",
	},
	edit:    [3]string{"leaf/leaf.ha", "'A'", "'B'"},
	env:     []string{"HAREPATH=$HAREPATH", "HARECACHE=$ROOT/hare-cache", "SOURCE_DATE_EPOCH=1600000000"},
	build:   []string{"hare", "build", "-v", "-j2", "-R", "-o", "$ROOT/program"},
	units:   printed(`(?m)^harec\t(?:.*/)?(.+)$`),
	want:    [4]string{"a project format::elf leaf middle other rt sys", "", "leaf middle", "leaf"},
	command: "harec",
	unnamed: "a project",
	local:   [4]string{"local", "", "local", "hit"},
	remote:  [4]string{"remote", "", "remote", "hit"},
	run:     [][]string{{"$ROOT/program"}},
}

var checks = append(append(native("C", "c", "c", "gcc"), native("C++", "cpp", "cpp", "g++")...),
	goCheck, swiftCheck, javaCheck, mavenCheck, kotlinCheck, scalaCheck, csharpCheck, c3Check, c3Object, hareCheck)
