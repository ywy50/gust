package jvmcheck

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type project struct {
	name, output, compiling, restored string
}

func (p project) restoredClasses(log []byte) bool {
	for line := range bytes.SplitSeq(log, []byte("\n")) {
		if bytes.Contains(line, []byte(p.restored)) &&
			(p.name != "sbt" || bytes.Contains(line, []byte("remote cache artifact extracted"))) {
			return true
		}
	}
	return false
}

func TestSbtClassRestore(t *testing.T) {
	p := project{name: "sbt", restored: "Some(cached-compile)"}
	hit := "[info] remote cache artifact extracted for example "
	miss := "[info] remote cache artifact not found for example "
	if p.restoredClasses([]byte(hit+"Some(cached-test)\n"+miss+p.restored)) ||
		!p.restoredClasses([]byte(hit+p.restored)) {
		t.Fatal("sbt requires a successful compile artifact extraction")
	}
}

func (p project) args(phase, location, remote string) []string {
	switch p.name {
	case "gradle":
		return []string{"--no-daemon", "--max-workers=2", "--console=plain", "--info", "--build-cache", "compileJava"}
	case "mvn":
		return []string{"-B", "-ntp", "-Dmaven.build.cache.remote.enabled=true",
			"-Dmaven.build.cache.remote.save.enabled=true", "-Dmaven.build.cache.remote.url=" + remote,
			"-Dmaven.build.cache.location=" + location, "package"}
	default:
		if phase == "restore" || phase == "edit" {
			return []string{"pullRemoteCache", "compile"}
		}
		return []string{"compile", "pushRemoteCache"}
	}
}

type output struct{ class, archive [sha256.Size]byte }

func artifact(t *testing.T, p project, dir string) output {
	t.Helper()
	file := filepath.Join(dir, p.output)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var result output
	if p.name == "mvn" {
		result.archive = sha256.Sum256(data)
		reader, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if e != nil {
			t.Fatal(e)
		}
		f, e := reader.Open("Answer.class")
		if e != nil {
			t.Fatal(e)
		}
		defer f.Close()
		data, err = io.ReadAll(f)
	}
	if err != nil || !bytes.HasPrefix(data, []byte{0xca, 0xfe, 0xba, 0xbe}) {
		t.Fatalf("invalid class output %s: %v", p.output, err)
	}
	result.class = sha256.Sum256(data)
	return result
}

func delegation(t *testing.T, log []byte, tool string, wrapped bool) {
	t.Helper()
	count := 0
	for line := range bytes.SplitSeq(log, []byte("\n")) {
		var e struct{ Event, Command, Reason, Worker string }
		if !bytes.HasPrefix(line, []byte("{")) || json.Unmarshal(line, &e) != nil || e.Event == "" {
			continue
		}
		if e.Event != "pass" || e.Command != tool || e.Reason == "" || e.Worker != "" {
			t.Fatalf("unexpected event %s", line)
		}
		count++
	}
	if wrapped && count != 1 || !wrapped && count != 0 {
		t.Fatalf("got %d delegation events with wrapped=%t", count, wrapped)
	}
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func verifyRepository(t *testing.T, root string) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(root, "*", "*", "*", "*-cached-compile.jar"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("expected one sbt compile artifact, got %d: %v", len(paths), err)
	}
	st, err := os.Stat(paths[0])
	if err != nil || st.Size() == 0 {
		t.Fatalf("missing sbt compile artifact: %v", err)
	}
	t.Logf("sbt published %d bytes of compiled classes and analysis", st.Size())
}

func TestNativeJVM(t *testing.T) {
	gust := os.Getenv("GUST_TEST_JVM")
	if gust == "" {
		t.Skip("make jvmcheck opts in to real tools and dependency downloads")
	}
	if !filepath.IsAbs(gust) || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		t.Fatal("use headless execution with an absolute Gust path")
	}
	for _, p := range []project{
		{"mvn", "target/answer-1.jar", "Compiling 1 source file", "Found cached build"},
		{"gradle", "build/classes/java/main/Answer.class", "Compiling with JDK Java compiler API", ":compileJava FROM-CACHE"},
		{"sbt", "target/scala-2.12/classes/Answer.class", "compiling 1 Java source", "Some(cached-compile)"},
	} {
		t.Run(p.name, func(t *testing.T) {
			home := t.TempDir()
			write(t, home+"/repositories", "[repositories]\nlocal\nmaven-central: https://repo.maven.apache.org/maven2/\n")
			reference := map[string]output{}
			failure := 0
			for _, route := range []string{"prepare", "plain", "gust"} {
				dir := t.TempDir()
				if err := os.CopyFS(dir, os.DirFS("testdata/"+p.name)); err != nil {
					t.Fatal(err)
				}
				remote, cache := serve(t)
				if p.name == "sbt" {
					remote = t.TempDir()
				}
				var cold output
				for _, phase := range []string{"cold", "restore", "edit", "error"} {
					if route == "prepare" && phase != "cold" {
						break
					}
					if err := os.RemoveAll(filepath.Join(dir, strings.Split(p.output, "/")[0])); err != nil {
						t.Fatal(err)
					}
					value := "42"
					if phase == "edit" {
						value = "43"
					} else if phase == "error" {
						value = "fixture_error"
					}
					write(t, dir+"/src/main/java/Answer.java", "public class Answer { public static int value(){ return "+value+"; } }\n")
					exe, args := p.name, p.args(phase, t.TempDir(), remote)
					if route == "gust" {
						exe, args = gust, append([]string{"--trace=json", p.name}, args...)
					}
					ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
					cmd := exec.CommandContext(ctx, exe, args...)
					cmd.Dir, cmd.WaitDelay = dir, 5*time.Second
					cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "USER=builder", "LANG=C.UTF-8",
						"GRADLE_USER_HOME=" + home + "/gradle", "FIXTURE_CACHE=" + remote, "GUST_WORKERS=-invalid",
						"COURSIER_REPOSITORIES=https://repo.maven.apache.org/maven2/",
						"JAVA_TOOL_OPTIONS=-XX:ActiveProcessorCount=2 -Djava.awt.headless=true -Duser.name=builder -Duser.home=" + home,
						"SBT_OPTS=-Dsbt.task.cpus=2 -Dsbt.log.noformat=true -Dsbt.override.build.repos=true -Dsbt.repository.config=" + home + "/repositories"}
					begin := time.Now()
					out, err := cmd.CombinedOutput()
					elapsed := time.Since(begin)
					cancel()
					if cmd.ProcessState == nil || (err != nil) != (phase == "error") {
						t.Fatalf("%s %s: %v\n%s", route, phase, err, out)
					}
					delegation(t, out, p.name, route == "gust")
					s := cmd.ProcessState
					tr := cache.take()
					t.Logf("%s %s wall=%s cpu=%s peakKiB=%d httpStored=%d httpLoaded=%d exit=%d", route, phase, elapsed.Round(time.Millisecond), s.UserTime()+s.SystemTime(), s.SysUsage().(*syscall.Rusage).Maxrss, tr.stored, tr.loaded, s.ExitCode())
					if phase == "error" {
						if !bytes.Contains(out, []byte("fixture_error")) || s.ExitCode() <= 0 || route == "gust" && s.ExitCode() != failure {
							t.Fatalf("unexpected compiler failure: %s", out)
						}
						failure = s.ExitCode()
						continue
					}
					hit := phase == "restore"
					if bytes.Contains(out, []byte(p.compiling)) == hit || p.restoredClasses(out) != hit ||
						p.name != "sbt" && (hit && tr.loaded == 0 || !hit && tr.stored == 0) {
						t.Fatalf("%s %s unexpected cache or compiler route: %s", route, phase, out)
					}
					data := artifact(t, p, dir)
					if phase == "cold" {
						cold = data
						if p.name == "sbt" {
							verifyRepository(t, remote)
						}
					}
					if phase == "restore" && cold != data || phase == "edit" && cold.class == data.class {
						t.Fatalf("bad %s class after %s", route, phase)
					}
					if route == "plain" {
						reference[phase] = data
					} else if route == "gust" && reference[phase] != data {
						t.Fatalf("Gust changed class after %s", phase)
					}
				}
			}
		})
	}
}
