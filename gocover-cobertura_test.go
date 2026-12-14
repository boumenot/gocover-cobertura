package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"
)

var SaveTestResults = false

func TestConvertSameLineFunctions(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/demo\n\ngo 1.26.0\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo.go"), []byte("package demo\n\nvar A, B = func() int { return 1 }, func() int { return 2 }\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo_test.go"), []byte("package demo\nimport \"testing\"\nfunc TestA(t *testing.T) { for range 3 { if A() != 1 { t.Fatal(\"unexpected value\") } } }\n"), 0o600))
	for _, mode := range []string{"set", "count", "atomic"} {
		t.Run(mode, func(t *testing.T) {
			profile := filepath.Join(dir, "coverage.txt")
			cmd := exec.Command("go", "test", "-covermode="+mode, "-coverprofile="+profile, ".")
			cmd.Dir = dir
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
			data, err := os.ReadFile(profile)
			require.NoError(t, err)
			var out bytes.Buffer
			require.NoError(t, convertStrict(bytes.NewReader(data), &out, &Ignore{}, dir))
			var cov Coverage
			require.NoError(t, xml.Unmarshal(out.Bytes(), &cov))
			require.Equal(t, int64(1), cov.LinesValid)
			require.Equal(t, int64(1), cov.LinesCovered)
			require.Equal(t, float32(1), cov.LineRate)
			require.Len(t, cov.Packages, 1)
			require.Len(t, cov.Packages[0].Classes, 1)
			class := cov.Packages[0].Classes[0]
			hits := int64(3)
			if mode == "set" {
				hits = 1
			}
			require.Equal(t, Lines{{Number: 3, Hits: hits}}, class.Lines)
			require.Len(t, class.Methods, 2)
			require.Equal(t, Lines{{Number: 3, Hits: hits}}, class.Methods[0].Lines)
			require.Equal(t, Lines{{Number: 3}}, class.Methods[1].Lines)
		})
	}
}

func TestClassSharedLines(t *testing.T) {
	originalByFiles := byFiles
	t.Cleanup(func() { byFiles = originalByFiles })
	for _, mode := range []string{"set", "count", "atomic"} {
		for _, groupByFiles := range []bool{false, true} {
			for _, sharedBlock := range []bool{false, true} {
				for _, declaration := range []string{
					"var A, B = func() int { return 1 }, func() int { return 2 }",
					"func A() int { return 1 }; func B() int { return 2 }",
					"var A, B = func() int { inner := func() int { return 1 }; return inner() }, func() int { return 2 }",
				} {
					t.Run(fmt.Sprintf("%s/by-files=%t/shared-block=%t/%s", mode, groupByFiles, sharedBlock, declaration), func(t *testing.T) {
						byFiles = groupByFiles
						dir := t.TempDir()
						pkg := &packages.Package{ID: "example.org/demo", Module: &packages.Module{Path: "example.org/demo", Dir: dir}}
						var profiles []*Profile
						hits := 3
						if mode == "set" {
							hits = 1
						}
						for _, name := range []string{"a.go", "b.go"} {
							filename := filepath.Join(dir, name)
							source := "package demo\n\n" + declaration + "\nfunc Miss() int { return 0 }\n"
							require.NoError(t, os.WriteFile(filename, []byte(source), 0o600))
							pkg.GoFiles = append(pkg.GoFiles, filename)
							profile := &Profile{FileName: pkg.ID + "/" + name, Mode: mode}
							if sharedBlock {
								profile.Blocks = append(profile.Blocks, ProfileBlock{StartLine: 3, StartCol: 1, EndLine: 3, EndCol: len(declaration) + 1, Count: hits})
							}
							endCol := strings.LastIndex(declaration, ",") + 1
							if strings.HasPrefix(declaration, "func ") {
								endCol = strings.Index(declaration, ";") + 1
							}
							profile.Blocks = append(profile.Blocks,
								ProfileBlock{StartLine: 3, StartCol: strings.Index(declaration, "{") + 1, EndLine: 3, EndCol: endCol, Count: hits},
								ProfileBlock{StartLine: 3, StartCol: strings.LastIndex(declaration, "{") + 1, EndLine: 3, EndCol: len(declaration) + 1},
								ProfileBlock{StartLine: 4, StartCol: 17, EndLine: 4, EndCol: 28},
							)
							profiles = append(profiles, profile)
						}
						cov := &Coverage{}
						_, err := cov.parseProfiles(profiles, map[string]*packages.Package{pkg.ID: pkg}, &Ignore{})
						require.NoError(t, err)
						data, err := xml.Marshal(cov)
						require.NoError(t, err)
						var decoded Coverage
						require.NoError(t, xml.Unmarshal(data, &decoded))
						require.Equal(t, int64(4), decoded.LinesValid)
						require.Equal(t, int64(2), decoded.LinesCovered)
						require.Equal(t, float32(0.5), decoded.LineRate)
						require.Len(t, decoded.Packages, 1)
						require.Equal(t, float32(0.5), decoded.Packages[0].LineRate)
						require.Len(t, decoded.Packages[0].Classes, 2)
						for i, class := range decoded.Packages[0].Classes {
							require.Equal(t, []string{"a.go", "b.go"}[i], class.Filename)
							require.Len(t, class.Methods, 3)
							expectedHits := int64(hits)
							secondHits := int64(0)
							if sharedBlock {
								secondHits = int64(hits)
								if mode != "set" {
									expectedHits *= 2
								}
							}
							require.Equal(t, Lines{{Number: 3, Hits: expectedHits}, {Number: 4}}, class.Lines)
							require.Equal(t, int64(2), class.NumLines())
							require.Equal(t, int64(1), class.NumLinesWithHits())
							require.Equal(t, float32(0.5), class.LineRate)
							require.Equal(t, "A", class.Methods[0].Name)
							require.Equal(t, Lines{{Number: 3, Hits: expectedHits}}, class.Methods[0].Lines)
							require.Equal(t, "B", class.Methods[1].Name)
							require.Equal(t, Lines{{Number: 3, Hits: secondHits}}, class.Methods[1].Lines)
							require.Equal(t, Lines{{Number: 4}}, class.Methods[2].Lines)
						}
					})
				}
			}
		}
	}
}

func TestPackageInitializerClosures(t *testing.T) {
	for _, expression := range []string{
		"%s", "(%s)()", "wrap(%s)", "handler(%s)", "[]func() int{%s}",
	} {
		for _, nonCode := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/non-code=%t", expression, nonCode), func(t *testing.T) {
				dir := t.TempDir()
				filename := filepath.Join(dir, "demo.go")
				body := "func() int {\n if false {\n  return 0\n }\n\n return 42\n\n}"
				require.NoError(t, os.WriteFile(filename, []byte("package demo\nvar Value = "+fmt.Sprintf(expression, body)+"\n"), 0o600))
				profile := &Profile{FileName: "example.org/demo/demo.go", Mode: "set", Blocks: []ProfileBlock{
					{StartLine: 2, StartCol: 13, EndLine: 3, EndCol: 11, Count: 1},
					{StartLine: 3, StartCol: 11, EndLine: 5, EndCol: 3, Count: 0},
					{StartLine: 7, StartCol: 2, EndLine: 9, EndCol: 2, Count: 1},
				}}
				pkg := &packages.Package{ID: "example.org/demo", GoFiles: []string{filename}, Module: &packages.Module{Path: "example.org/demo", Dir: dir}}
				cov := &Coverage{}
				_, err := cov.parseProfiles([]*Profile{profile}, map[string]*packages.Package{pkg.ID: pkg}, &Ignore{NonCodeLines: nonCode})
				require.NoError(t, err)
				require.Len(t, cov.Packages, 1)
				require.Len(t, cov.Packages[0].Classes, 1)
				class := cov.Packages[0].Classes[0]
				require.Len(t, class.Methods, 1)
				require.Equal(t, "Value", class.Methods[0].Name)
				expected := int64(7)
				uncovered := int64(2)
				if nonCode {
					expected = 4
					uncovered = 1
				}
				require.Equal(t, expected, cov.LinesValid)
				require.Equal(t, expected-uncovered, cov.LinesCovered)
				require.Contains(t, class.Lines, &Line{Number: 4, Hits: 0})
				require.Contains(t, class.Lines, &Line{Number: 7, Hits: 1})
			})
		}
	}
}

func TestPackageInitializerNestedClosure(t *testing.T) {
	dir := t.TempDir()
	filename := filepath.Join(dir, "demo.go")
	require.NoError(t, os.WriteFile(filename, []byte("package demo\nvar Value = (func() int {\n var inner = func() int {\n  return 42\n }\n return inner()\n})()\n"), 0o600))
	profile := &Profile{FileName: "example.org/demo/demo.go", Mode: "set", Blocks: []ProfileBlock{
		{StartLine: 2, StartCol: 24, EndLine: 7, EndCol: 2, Count: 1},
	}}
	pkg := &packages.Package{ID: "example.org/demo", GoFiles: []string{filename}, Module: &packages.Module{Path: "example.org/demo", Dir: dir}}
	cov := &Coverage{}
	_, err := cov.parseProfiles([]*Profile{profile}, map[string]*packages.Package{pkg.ID: pkg}, &Ignore{})
	require.NoError(t, err)
	require.Len(t, cov.Packages[0].Classes, 1)
	require.Len(t, cov.Packages[0].Classes[0].Methods, 1)
	require.Equal(t, int64(6), cov.LinesValid)
}

func Test_Main(t *testing.T) {
	fname := filepath.Join(os.TempDir(), "stdout")
	temp, err := os.Create(fname)
	require.NoError(t, err)
	os.Stdout = temp
	main()
	outputBytes, err := os.ReadFile(fname)
	require.NoError(t, err)

	outputString := string(outputBytes)
	require.Contains(t, outputString, xml.Header)
	require.Contains(t, outputString, coberturaDTDDecl)
}

func TestConvertParseProfilesError(t *testing.T) {
	pipe2rd, pipe2wr := io.Pipe()
	defer func() {
		err := pipe2rd.Close()
		require.NoError(t, err)
		err = pipe2wr.Close()
		require.NoError(t, err)
	}()
	err := convert(strings.NewReader("invalid data"), pipe2wr, &Ignore{})
	require.Error(t, err)
	require.Equal(t, `line 1: bad mode line: "invalid data"`, err.Error())
}

func TestConvertMalformedRecords(t *testing.T) {
	const valid = "example.org/demo/demo.go:10.2,12.3 1 0"
	for _, record := range []string{
		"example.org/demo/demo.go:10.2,12.3 1",
		"not a coverage record",
		"example.org/demo/demo.go:10x2,12y3 1 0",
		"example.org/demo/demo.go:10.2,12.3 1 -1",
		"example.org/demo/demo.go:10.2,12.3 1 0 extra",
		"example.org/demo/demo.go:999999999999999999999999.2,12.3 1 0",
		"example.org/demo/demo.go:10.2,12.3 1 999999999999999999999999",
	} {
		for _, before := range []bool{false, true} {
			for _, strictMode := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/before=%t/strict=%t", record, before, strictMode), func(t *testing.T) {
					data := "mode: set\n" + record + "\n" + valid + "\n"
					line := 2
					if !before {
						data = "mode: set\n" + valid + "\n\n" + record
						line = 4
					}
					var out bytes.Buffer
					var err error
					if strictMode {
						err = convertStrict(strings.NewReader(data), &out, &Ignore{})
					} else {
						err = convert(strings.NewReader(data), &out, &Ignore{})
					}
					require.ErrorContains(t, err, fmt.Sprintf("line %d:", line))
					require.ErrorContains(t, err, record)
					require.NotContains(t, err.Error(), "profile(s) skipped")
					require.Empty(t, out.String())
					profiles, err := ParseProfiles(strings.NewReader(data), &Ignore{Files: regexp.MustCompile("demo")})
					require.Error(t, err, "ignored files must still have well-formed records")
					require.Nil(t, profiles)
				})
			}
		}
	}
}

func TestParseProfilesBlankLinesAndFinalRecord(t *testing.T) {
	for _, mode := range []string{"set", "count", "atomic"} {
		for _, blanks := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/blanks=%t", mode, blanks), func(t *testing.T) {
				data := "mode: " + mode + "\n"
				if blanks {
					data += "\n \t\n"
				}
				data += "example.org/demo/demo.go:10.2,12.3 1 7"
				profiles, err := ParseProfiles(strings.NewReader(data), &Ignore{})
				require.NoError(t, err)
				require.Equal(t, []*Profile{{FileName: "example.org/demo/demo.go", Mode: mode,
					Blocks: []ProfileBlock{{StartLine: 10, StartCol: 2, EndLine: 12, EndCol: 3, NumStmt: 1, Count: 7}},
				}}, profiles)
			})
		}
	}
	profiles, err := ParseProfiles(strings.NewReader("mode: set\n\n \t\n"), &Ignore{})
	require.NoError(t, err)
	require.Empty(t, profiles)
	_, err = ParseProfiles(strings.NewReader("\nmode: set\n"), &Ignore{})
	require.ErrorContains(t, err, "line 1: bad mode line")
}

func TestConvertValidFinalRecord(t *testing.T) {
	data, err := os.ReadFile("testdata/testdata_set.txt")
	require.NoError(t, err)
	for _, mode := range []string{"set", "count", "atomic"} {
		for _, strictMode := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/strict=%t", mode, strictMode), func(t *testing.T) {
				input := strings.Replace(string(data), "mode: set\n", "mode: "+mode+"\n\n \t\n", 1)
				input = strings.TrimRight(input, "\n")
				var out bytes.Buffer
				if strictMode {
					require.NoError(t, convertStrict(strings.NewReader(input), &out, &Ignore{}))
				} else {
					require.NoError(t, convert(strings.NewReader(input), &out, &Ignore{}))
				}
				var cov Coverage
				require.NoError(t, xml.Unmarshal(out.Bytes(), &cov))
				require.Positive(t, cov.LinesValid)
				require.Positive(t, cov.LinesCovered)
			})
		}
	}
}

func TestConvertOutputError(t *testing.T) {
	pipe2rd, pipe2wr := io.Pipe()
	err := pipe2wr.Close()
	require.NoError(t, err)
	defer func() { err := pipe2rd.Close(); require.NoError(t, err) }()
	err = convert(strings.NewReader("mode: set"), pipe2wr, &Ignore{})
	require.Error(t, err)
	require.Equal(t, "io: read/write on closed pipe", err.Error())
}

func TestConvertEmpty(t *testing.T) {
	for _, test := range []struct {
		name string
		data string
	}{
		{name: "header-only", data: "mode: set\n"},
		{name: "all-files-filtered", data: "mode: set\nexample.org/demo/demo.go:2.1,2.20 1 1\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out bytes.Buffer
			require.NoError(t, convert(strings.NewReader(test.data), &out, &Ignore{Files: regexp.MustCompile(`.*`)}))
			require.NotContains(t, out.String(), "NaN")
			require.NotContains(t, out.String(), "Inf")
			var cov Coverage
			require.NoError(t, xml.Unmarshal(out.Bytes(), &cov))
			require.Equal(t, "coverage", cov.XMLName.Local)
			require.Nil(t, cov.Sources)
			require.Nil(t, cov.Packages)
			require.Zero(t, cov.LineRate)
			require.Zero(t, cov.LinesValid)
			require.Zero(t, cov.LinesCovered)
		})
	}
}

func TestConvertRootIgnorePaths(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/demo\n\ngo 1.26.0\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package demo\nfunc Main() int { return 1 }\n"), 0o600))
	data := "mode: set\nexample.org/demo/main.go:2.17,2.29 1 1\n"
	for _, test := range []struct {
		name     string
		dirs     string
		files    string
		expected int64
	}{
		{name: "dot-directory", dirs: `^\.`, expected: 1},
		{name: "relative-filename", files: `^main\.go$`, expected: 1},
		{name: "qualified-directory", dirs: `^example\.org/demo$`},
		{name: "qualified-filename", files: `^example\.org/demo/main\.go$`},
	} {
		for _, generated := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/generated=%t", test.name, generated), func(t *testing.T) {
				ignore := &Ignore{GeneratedFiles: generated}
				if test.dirs != "" {
					ignore.Dirs = regexp.MustCompile(test.dirs)
				}
				if test.files != "" {
					ignore.Files = regexp.MustCompile(test.files)
				}
				var out bytes.Buffer
				require.NoError(t, convertStrict(strings.NewReader(data), &out, ignore, dir))
				var cov Coverage
				require.NoError(t, xml.Unmarshal(out.Bytes(), &cov))
				require.Equal(t, test.expected, cov.LinesValid)
				require.Equal(t, test.expected, cov.LinesCovered)
				if test.expected > 0 {
					require.Equal(t, "main.go", cov.Packages[0].Classes[0].Filename)
				}
			})
		}
	}
}

func TestConvertGeneratedFilesAcrossModules(t *testing.T) {
	for _, generatedModule := range []string{"a", "b"} {
		t.Run("generated="+generatedModule, func(t *testing.T) {
			dir := t.TempDir()
			workfile := filepath.Join(dir, "go.work")
			require.NoError(t, os.WriteFile(workfile, []byte("go 1.26.0\n\nuse (\n ./a\n ./b\n)\n"), 0o600))
			t.Setenv("GOWORK", workfile)
			var data strings.Builder
			data.WriteString("mode: set\n")
			handwrittenPackage := ""
			for _, module := range []string{"a", "b"} {
				moduleDir := filepath.Join(dir, module)
				require.NoError(t, os.MkdirAll(filepath.Join(moduleDir, "pkg"), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(moduleDir, "go.mod"), []byte("module example.org/"+module+"\n\ngo 1.26.0\n"), 0o600))
				source := "package pkg\nfunc Foo() int { return 1 }\n"
				line := 2
				if module == generatedModule {
					source = "// Code generated by demo. DO NOT EDIT.\n" + source
					line++
				} else {
					handwrittenPackage = "example.org/" + module + "/pkg"
				}
				require.NoError(t, os.WriteFile(filepath.Join(moduleDir, "pkg", "foo.go"), []byte(source), 0o600))
				fmt.Fprintf(&data, "example.org/%s/pkg/foo.go:%d.16,%d.28 1 1\n", module, line, line)
			}
			var out bytes.Buffer
			require.NoError(t, convertStrict(strings.NewReader(data.String()), &out, &Ignore{GeneratedFiles: true}, dir))
			var cov Coverage
			require.NoError(t, xml.Unmarshal(out.Bytes(), &cov))
			require.Len(t, cov.Packages, 1)
			require.Equal(t, handwrittenPackage, cov.Packages[0].Name)
			require.Len(t, cov.Packages[0].Classes, 1)
			require.Equal(t, "pkg/foo.go", filepath.ToSlash(cov.Packages[0].Classes[0].Filename))
			require.Equal(t, int64(1), cov.LinesValid)
			require.Equal(t, int64(1), cov.LinesCovered)
		})
	}
}

func TestHitRate(t *testing.T) {
	for _, test := range []struct {
		name    string
		lines   Lines
		covered int64
		rate    float32
	}{
		{name: "nil"},
		{name: "empty", lines: Lines{}},
		{name: "uncovered", lines: Lines{{Number: 1}}},
		{name: "covered", lines: Lines{{Number: 1, Hits: 3}}, covered: 1, rate: 1},
		{name: "partial", lines: Lines{{Number: 1, Hits: 2}, {Number: 2}, {Number: 3}}, covered: 1, rate: float32(1) / 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			method := &Method{Lines: test.lines}
			class := &Class{Methods: []*Method{{}, method}, Lines: test.lines}
			pkg := &Package{Classes: []*Class{{}, class}}
			cov := &Coverage{Packages: []*Package{{}, pkg}}
			for _, scope := range []struct {
				name    string
				rate    float32
				valid   int64
				covered int64
			}{
				{"lines", test.lines.HitRate(), test.lines.NumLines(), test.lines.NumLinesWithHits()},
				{"method", method.HitRate(), method.NumLines(), method.NumLinesWithHits()},
				{"class", class.HitRate(), class.NumLines(), class.NumLinesWithHits()},
				{"package", pkg.HitRate(), pkg.NumLines(), pkg.NumLinesWithHits()},
				{"report", cov.HitRate(), cov.NumLines(), cov.NumLinesWithHits()},
			} {
				t.Run(scope.name, func(t *testing.T) {
					require.Equal(t, test.rate, scope.rate)
					require.Equal(t, int64(len(test.lines)), scope.valid)
					require.Equal(t, test.covered, scope.covered)
				})
			}
		})
	}
}

func TestParseProfilesEmptyRates(t *testing.T) {
	dir := t.TempDir()
	filename := filepath.Join(dir, "demo.go")
	require.NoError(t, os.WriteFile(filename, []byte("package demo\ntype Empty struct{}\nfunc (Empty) Run() {}\nfunc Full() int { return 1 }\n"), 0o600))
	pkg := &packages.Package{ID: "example.org/demo", GoFiles: []string{filename}, Module: &packages.Module{Path: "example.org/demo", Dir: dir}}
	for _, measured := range []bool{false, true} {
		t.Run(fmt.Sprintf("measured=%t", measured), func(t *testing.T) {
			profile := &Profile{FileName: "example.org/demo/demo.go", Mode: "set"}
			var expected int64
			if measured {
				profile.Blocks = []ProfileBlock{{StartLine: 4, StartCol: 17, EndLine: 4, EndCol: 27, Count: 1}}
				expected = 1
			}
			cov := &Coverage{}
			_, err := cov.parseProfiles([]*Profile{profile}, map[string]*packages.Package{pkg.ID: pkg}, &Ignore{})
			require.NoError(t, err)
			require.Equal(t, expected, cov.LinesValid)
			require.Equal(t, expected, cov.LinesCovered)
			require.Equal(t, float32(expected), cov.LineRate)
			require.Len(t, cov.Packages, 1)
			require.Equal(t, float32(expected), cov.Packages[0].LineRate)
			require.Len(t, cov.Packages[0].Classes, 2)
			for _, class := range cov.Packages[0].Classes {
				require.Len(t, class.Methods, 1)
				rate := float32(0)
				if measured && class.Name != "Empty" {
					rate = 1
				}
				require.Equal(t, rate, class.LineRate)
				require.Equal(t, rate, class.Methods[0].LineRate)
			}
			data, err := xml.Marshal(cov)
			require.NoError(t, err)
			require.NotContains(t, string(data), "NaN")
			require.NotContains(t, string(data), "Inf")
		})
	}
}

func TestParseProfileNilPackages(t *testing.T) {
	v := Coverage{}
	profile := Profile{FileName: "does-not-exist"}
	_, err := v.parseProfile(&profile, nil, &Ignore{})
	require.NoError(t, err)
}

func TestParseProfileEmptyPackages(t *testing.T) {
	v := Coverage{}
	profile := Profile{FileName: "does-not-exist"}
	_, err := v.parseProfile(&profile, &packages.Package{}, &Ignore{})
	require.NoError(t, err)
}

func TestParseProfileDoesNotExist(t *testing.T) {
	v := Coverage{}
	profile := Profile{FileName: "does-not-exist"}

	pkg := packages.Package{
		Name:   "does-not-exist",
		Module: &packages.Module{},
	}

	_, err := v.parseProfile(&profile, &pkg, &Ignore{})
	require.NoError(t, err)
}

func TestConvertBuildExcludedFiles(t *testing.T) {
	for _, excluded := range []string{"integration.go", "platform_windows.go", "platform_linux.go"} {
		if strings.Contains(excluded, "_"+runtime.GOOS+".go") {
			continue
		}
		t.Run(excluded, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/tagged\n\ngo 1.26.0\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "plain.go"), []byte("package tagged\nfunc Plain() int { return 1 }\n"), 0o600))
			source := "package tagged\nfunc Excluded() int { return 2 }\n"
			line := 2
			if excluded == "integration.go" {
				source = "//go:build integration\n\n" + source
				line = 4
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, excluded), []byte(source), 0o600))
			t.Setenv("GOFLAGS", "")
			data := fmt.Sprintf("mode: set\nexample.org/tagged/plain.go:2.18,2.30 1 1\nexample.org/tagged/%s:%d.21,%d.33 1 0\n", excluded, line, line)
			warnings, err := os.CreateTemp(t.TempDir(), "warnings")
			require.NoError(t, err)
			defer warnings.Close()
			original := os.Stderr
			os.Stderr = warnings
			defer func() { os.Stderr = original }()
			var out bytes.Buffer
			skipped, err := convertInternal(strings.NewReader(data), &out, &Ignore{}, dir)
			require.NoError(t, err)
			require.Equal(t, 1, skipped)
			var cov Coverage
			require.NoError(t, xml.Unmarshal(out.Bytes(), &cov))
			require.Equal(t, int64(1), cov.LinesValid)
			require.Equal(t, int64(1), cov.LinesCovered)
			require.ErrorContains(t, convertStrict(strings.NewReader(data), io.Discard, &Ignore{}, dir), "1 profile(s) skipped")
			warningData, err := os.ReadFile(warnings.Name())
			require.NoError(t, err)
			require.Contains(t, string(warningData), "warning: skipping profile example.org/tagged/"+excluded)
			require.Contains(t, string(warningData), "build tags")
			if excluded == "integration.go" {
				t.Setenv("GOFLAGS", "-tags=integration")
				require.NoError(t, convertStrict(strings.NewReader(data), io.Discard, &Ignore{}, dir))
			}
		})
	}
}

func TestParseProfileInvalidSource(t *testing.T) {
	dir := t.TempDir()
	filename := filepath.Join(dir, "broken.go")
	require.NoError(t, os.WriteFile(filename, []byte("package broken\nfunc {\n"), 0o600))
	pkg := &packages.Package{GoFiles: []string{filename}, Module: &packages.Module{Path: "example.org/broken"}}
	cov := &Coverage{}
	skipped, err := cov.parseProfile(&Profile{FileName: "example.org/broken/broken.go"}, pkg, &Ignore{})
	require.Error(t, err)
	require.False(t, skipped)
}

func TestParseProfileNotReadable(t *testing.T) {
	v := Coverage{}
	profile := Profile{FileName: os.DevNull}
	_, err := v.parseProfile(&profile, nil, &Ignore{})
	require.NoError(t, err)
}

func TestParseProfilePermissionDenied(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod is not supported by Windows")
	}

	tempFile, err := os.CreateTemp("", "not-readable")
	require.NoError(t, err)

	defer func() { err := os.Remove(tempFile.Name()); require.NoError(t, err) }()
	err = tempFile.Chmod(0o00)
	require.NoError(t, err)
	v := Coverage{}
	profile := Profile{FileName: tempFile.Name()}
	pkg := packages.Package{
		GoFiles: []string{
			tempFile.Name(),
		},
		Module: &packages.Module{
			Path: filepath.Dir(tempFile.Name()),
		},
	}
	_, err = v.parseProfile(&profile, &pkg, &Ignore{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "permission denied")
}

// TestConvertNilModule verifies that convert does not panic when
// packages.Load returns a package with a nil Module field. This can happen
// when:
//   - The profile references a standard library package (e.g. "fmt"),
//     which is not part of any Go module.
//   - The code is built in GOPATH mode without module support.
//   - A dependency fails to fully resolve (e.g. private repo auth
//     failures, missing transitive dependencies), causing packages.Load
//     to return a partially populated Package with Module == nil.
func TestConvertNilModule(t *testing.T) {
	// A coverage profile referencing a stdlib package triggers the nil
	// Module path because standard library packages have no module info.
	data := "mode: set\nfmt/print.go:1.1,1.1 1 1\n"

	pipe2rd, pipe2wr := io.Pipe()
	var convertErr error
	go func() {
		convertErr = convert(strings.NewReader(data), pipe2wr, &Ignore{})
		pipe2wr.Close()
	}()

	// Drain the reader so the goroutine can complete.
	_, _ = io.ReadAll(pipe2rd)

	// The convert function must not panic. It may return an error (e.g.
	// because the file doesn't exist on disk) but a nil-pointer
	// dereference panic is the bug we are guarding against.
	require.NotPanics(t, func() {
		// The goroutine already ran; this is here only as a safety assertion.
	})
	_ = convertErr // error is acceptable; panic is not
}

func TestConvertSetMode(t *testing.T) {
	pipe1rd, err := os.Open("testdata/testdata_set.txt")
	require.NoError(t, err)

	pipe2rd, pipe2wr := io.Pipe()

	var convwr io.Writer = pipe2wr
	if SaveTestResults {
		testwr, err := os.Create("testdata/testdata_set.xml")
		if err != nil {
			t.Fatal("Can't open output testdata.", err)
		}
		defer func() { err := testwr.Close(); require.NoError(t, err) }()
		convwr = io.MultiWriter(convwr, testwr)
	}

	go func() {
		err := convert(pipe1rd, convwr, &Ignore{
			GeneratedFiles: true,
			Files:          regexp.MustCompile(`[\\/]func[45]\.go$`),
		})
		if err != nil {
			panic(err)
		}
	}()

	v := Coverage{}
	dec := xml.NewDecoder(pipe2rd)
	err = dec.Decode(&v)
	require.NoError(t, err)

	require.Equal(t, "coverage", v.XMLName.Local)
	require.Len(t, v.Sources, 1)
	require.Len(t, v.Packages, 1)

	p := v.Packages[0]
	require.Equal(t, "github.com/boumenot/gocover-cobertura/testdata", strings.TrimRight(p.Name, "/"))
	require.NotNil(t, p.Classes)
	require.Len(t, p.Classes, 2)

	c := p.Classes[0]
	require.Equal(t, "-", c.Name)
	require.Equal(t, "testdata/func1.go", c.Filename)
	require.NotNil(t, c.Methods)
	require.Len(t, c.Methods, 1)
	require.NotNil(t, c.Lines)
	require.Len(t, c.Lines, 4)

	m := c.Methods[0]
	require.Equal(t, "Func1", m.Name)
	require.NotNil(t, c.Lines)
	require.Len(t, c.Lines, 4)

	var l *Line
	if l = m.Lines[0]; l.Number != 4 || l.Hits != 1 {
		t.Errorf("unmatched line: Number:%d, Hits:%d", l.Number, l.Hits)
	}
	// Line 5 is partially covered (coverage up to column 16), but Cobertura doesn't support partial hits, so it should be counted as covered.
	if l = m.Lines[1]; l.Number != 5 || l.Hits != 1 {
		t.Errorf("unmatched line: Number:%d, Hits:%d", l.Number, l.Hits)
	}
	if l = m.Lines[2]; l.Number != 6 || l.Hits != 0 {
		t.Errorf("unmatched line: Number:%d, Hits:%d", l.Number, l.Hits)
	}
	if l = m.Lines[3]; l.Number != 7 || l.Hits != 0 {
		t.Errorf("unmatched line: Number:%d, Hits:%d", l.Number, l.Hits)
	}

	if l = c.Lines[0]; l.Number != 4 || l.Hits != 1 {
		t.Errorf("unmatched line: Number:%d, Hits:%d", l.Number, l.Hits)
	}
	if l = c.Lines[1]; l.Number != 5 || l.Hits != 1 {
		t.Errorf("unmatched line: Number:%d, Hits:%d", l.Number, l.Hits)
	}
	if l = c.Lines[2]; l.Number != 6 || l.Hits != 0 {
		t.Errorf("unmatched line: Number:%d, Hits:%d", l.Number, l.Hits)
	}
	if l = c.Lines[3]; l.Number != 7 || l.Hits != 0 {
		t.Errorf("unmatched line: Number:%d, Hits:%d", l.Number, l.Hits)
	}

	c = p.Classes[1]
	require.Equal(t, "Type1", c.Name)
	require.Equal(t, "testdata/func2.go", c.Filename)
	require.NotNil(t, c.Methods)
	require.Len(t, c.Methods, 3)
}

// TestConvertByFilesMode verifies that the -by-files flag causes class
// names to be derived from the file path (dot-separated) instead of
// the receiver type name.
func TestConvertByFilesMode(t *testing.T) {
	// Set the global flag and restore after test.
	byFiles = true
	defer func() { byFiles = false }()

	pipe1rd, err := os.Open("testdata/testdata_set.txt")
	require.NoError(t, err)

	pipe2rd, pipe2wr := io.Pipe()

	go func() {
		err := convert(pipe1rd, pipe2wr, &Ignore{
			GeneratedFiles: true,
			Files:          regexp.MustCompile(`[\\/]func[45]\.go$`),
		})
		if err != nil {
			panic(err)
		}
	}()

	v := Coverage{}
	dec := xml.NewDecoder(pipe2rd)
	err = dec.Decode(&v)
	require.NoError(t, err)

	require.Len(t, v.Packages, 1)
	p := v.Packages[0]
	require.NotNil(t, p.Classes)

	// With -by-files, each file gets its own class with a dot-separated
	// path name instead of receiver type names like "-" or "Type1".
	classNames := make(map[string]bool)
	for _, c := range p.Classes {
		classNames[c.Name] = true
	}

	// Should NOT contain receiver-based names.
	require.NotContains(t, classNames, "-",
		"class name should not be '-' in by-files mode")
	require.NotContains(t, classNames, "Type1",
		"class name should not be receiver type in by-files mode")

	// Should contain dot-separated file paths.
	require.Contains(t, classNames, "testdata.func1.go",
		"class name should be dot-separated file path")
	require.Contains(t, classNames, "testdata.func2.go",
		"class name should be dot-separated file path")
}

// TestConvertInitFunc verifies that init() functions are included in
// coverage output. init() is a regular FuncDecl with no receiver.
func TestConvertInitFunc(t *testing.T) {
	pipe1rd, err := os.Open("testdata/testdata_init.txt")
	require.NoError(t, err)

	pipe2rd, pipe2wr := io.Pipe()

	go func() {
		err := convert(pipe1rd, pipe2wr, &Ignore{})
		if err != nil {
			panic(err)
		}
	}()

	v := Coverage{}
	dec := xml.NewDecoder(pipe2rd)
	err = dec.Decode(&v)
	require.NoError(t, err)

	require.Len(t, v.Packages, 1)
	p := v.Packages[0]
	require.NotNil(t, p.Classes)

	var methods []string
	for _, c := range p.Classes {
		if c.Filename == "testdata/func_init.go" {
			for _, m := range c.Methods {
				methods = append(methods, m.Name)
			}
		}
	}

	require.Contains(t, methods, "init",
		"init() function should be included in coverage output")
}

// TestConvertClosureArg verifies that anonymous functions passed as
// arguments (e.g. sort.Slice callback) are covered by the enclosing
// FuncDecl. Since Visit returns nil after processing a FuncDecl, the
// closure is NOT visited separately — its lines are counted as part
// of the parent function's line range.
func TestConvertClosureArg(t *testing.T) {
	pipe1rd, err := os.Open("testdata/testdata_closure_arg.txt")
	require.NoError(t, err)

	pipe2rd, pipe2wr := io.Pipe()

	go func() {
		err := convert(pipe1rd, pipe2wr, &Ignore{})
		if err != nil {
			panic(err)
		}
	}()

	v := Coverage{}
	dec := xml.NewDecoder(pipe2rd)
	err = dec.Decode(&v)
	require.NoError(t, err)

	require.Len(t, v.Packages, 1)
	p := v.Packages[0]

	// Should have exactly one class with one method.
	var totalMethods int
	var totalLines int
	for _, c := range p.Classes {
		if c.Filename == "testdata/func_closure_arg.go" {
			for _, m := range c.Methods {
				totalMethods++
				totalLines += len(m.Lines)
			}
		}
	}

	require.Equal(t, 1, totalMethods,
		"closure arg should not create a separate method")
	require.Greater(t, totalLines, 0,
		"closure lines should be covered by enclosing FuncDecl")
}

// TestConvertReceiverTypes verifies that class names are correctly
// derived from various receiver types: value receivers, pointer
// receivers (star trimmed), and different type names.
func TestConvertReceiverTypes(t *testing.T) {
	pipe1rd, err := os.Open("testdata/testdata_receivers.txt")
	require.NoError(t, err)

	pipe2rd, pipe2wr := io.Pipe()

	go func() {
		err := convert(pipe1rd, pipe2wr, &Ignore{})
		if err != nil {
			panic(err)
		}
	}()

	v := Coverage{}
	dec := xml.NewDecoder(pipe2rd)
	err = dec.Decode(&v)
	require.NoError(t, err)

	require.Len(t, v.Packages, 1)
	p := v.Packages[0]

	// Build map of class name -> method names.
	classMap := make(map[string][]string)
	for _, c := range p.Classes {
		if c.Filename == "testdata/func_receivers.go" {
			for _, m := range c.Methods {
				classMap[c.Name] = append(classMap[c.Name], m.Name)
			}
		}
	}

	// Value receiver: MyService -> class "MyService"
	require.Contains(t, classMap, "MyService",
		"value receiver should produce class named after type")
	require.Contains(t, classMap["MyService"], "Handle")

	// Pointer receiver: *MyService -> class "MyService" (star trimmed)
	require.Contains(t, classMap["MyService"], "Process",
		"pointer receiver should map to same class as value receiver")

	// Different type: *Wrapper -> class "Wrapper"
	require.Contains(t, classMap, "Wrapper")
	require.Contains(t, classMap["Wrapper"], "Run")
}

// TestConvertMultipleFiles verifies that a coverage profile spanning
// multiple files within one package produces the correct class/method
// structure with methods grouped by their respective files and types.
func TestConvertMultipleFiles(t *testing.T) {
	pipe1rd, err := os.Open("testdata/testdata_multi_file.txt")
	require.NoError(t, err)

	pipe2rd, pipe2wr := io.Pipe()

	go func() {
		err := convert(pipe1rd, pipe2wr, &Ignore{})
		if err != nil {
			panic(err)
		}
	}()

	v := Coverage{}
	dec := xml.NewDecoder(pipe2rd)
	err = dec.Decode(&v)
	require.NoError(t, err)

	require.Len(t, v.Packages, 1)
	p := v.Packages[0]

	// Collect filenames and class names.
	filenames := make(map[string]bool)
	classNames := make(map[string]bool)
	for _, c := range p.Classes {
		filenames[c.Filename] = true
		classNames[c.Name] = true
	}

	// Should have classes from multiple files.
	require.Contains(t, filenames, "testdata/func1.go")
	require.Contains(t, filenames, "testdata/func_init.go")
	require.Contains(t, filenames, "testdata/func_receivers.go")

	// Should have both package-level ("-") and receiver-based classes.
	require.Contains(t, classNames, "-",
		"package-level functions should have class '-'")
	require.Contains(t, classNames, "MyService",
		"receiver methods should have type-based class")

	// Lines should sum correctly across all classes.
	require.Greater(t, v.LinesValid, int64(0))
	require.Greater(t, v.LinesCovered, int64(0))
}

// TestConvertCountMode verifies that in "count" mode, hit counts are
// summed (not OR'd) when the same line appears in multiple blocks.
func TestConvertCountMode(t *testing.T) {
	pipe1rd, err := os.Open("testdata/testdata_count.txt")
	require.NoError(t, err)

	pipe2rd, pipe2wr := io.Pipe()

	go func() {
		err := convert(pipe1rd, pipe2wr, &Ignore{})
		if err != nil {
			panic(err)
		}
	}()

	v := Coverage{}
	dec := xml.NewDecoder(pipe2rd)
	err = dec.Decode(&v)
	require.NoError(t, err)

	require.Len(t, v.Packages, 1)
	p := v.Packages[0]
	require.Len(t, p.Classes, 1)
	c := p.Classes[0]
	require.Len(t, c.Methods, 1)
	m := c.Methods[0]

	// Line 4 appears in two blocks with counts 3 and 2 — should sum to 5.
	var line4 *Line
	var line5 *Line
	for _, l := range m.Lines {
		switch l.Number {
		case 4:
			line4 = l
		case 5:
			line5 = l
		}
	}

	require.NotNil(t, line4, "line 4 should exist")
	require.Equal(t, int64(5), line4.Hits,
		"count mode should sum hits (3+2=5)")

	require.NotNil(t, line5, "line 5 should exist")
	require.Equal(t, int64(6), line5.Hits,
		"count mode should sum hits across all overlapping blocks")
}

// TestConvertOverlappingBlocks verifies deduplication of coverage blocks
// that overlap on line boundaries. This occurs with -coverpkg, where go
// test produces separate blocks from each test package that may cover
// different spans of the same lines.
//
// The test profile has overlapping blocks for func_overlap.go:
//
//	Block A: 9.30,10.13 (hit)   — covers lines 9-10
//	Block B: 10.13,12.3 (miss)  — covers lines 10-12
//	Block C: 12.3,13.2  (hit)   — covers line 12-13
//	Block D: 9.30,12.3  (hit)   — covers lines 9-12 (same start as A, different end)
//	Block E: 12.3,13.2  (miss)  — covers line 12-13
//
// BUG: The old AddOrUpdateLine only checks the *last* added line for
// deduplication. When overlapping blocks produce non-adjacent duplicate
// line entries, they are added as separate entries instead of merged.
// This results in 10 line entries instead of 5, with some lines showing
// hits=0 even though another entry for the same line has hits=1.
//
// See: https://github.com/boumenot/gocover-cobertura/pull/24
func TestConvertOverlappingBlocks(t *testing.T) {
	pipe1rd, err := os.Open("testdata/testdata_overlap.txt")
	require.NoError(t, err)

	pipe2rd, pipe2wr := io.Pipe()

	go func() {
		err := convert(pipe1rd, pipe2wr, &Ignore{})
		if err != nil {
			panic(err)
		}
	}()

	v := Coverage{}
	dec := xml.NewDecoder(pipe2rd)
	err = dec.Decode(&v)
	require.NoError(t, err)

	require.Equal(t, "coverage", v.XMLName.Local)
	require.Len(t, v.Packages, 1)

	p := v.Packages[0]
	require.NotNil(t, p.Classes)
	require.Len(t, p.Classes, 1)

	c := p.Classes[0]
	require.Equal(t, "-", c.Name)
	require.Equal(t, "testdata/func_overlap.go", c.Filename)
	require.Len(t, c.Methods, 1)

	m := c.Methods[0]
	require.Equal(t, "FuncOverlap", m.Name)

	// With PR #24's fix, overlapping blocks are properly deduplicated.
	// All 5 lines should be unique and covered (OR of overlapping blocks).
	require.Equal(t, 5, len(m.Lines),
		"expected 5 unique lines after dedup fix")

	for _, l := range m.Lines {
		require.Equal(t, int64(1), l.Hits,
			"line %d should be covered (OR of overlapping blocks)", l.Number)
	}
}

// TestConvertGlobalVarFunc verifies that package-level variable functions
// (e.g. `var Foo = func() { ... }`) have their coverage lines included.
// Previously these were dropped because the AST visitor only matched
// *ast.FuncDecl, and variable functions are *ast.ValueSpec.
//
// See: https://github.com/boumenot/gocover-cobertura/pull/25
func TestConvertGlobalVarFunc(t *testing.T) {
	pipe1rd, err := os.Open("testdata/testdata_varfunc.txt")
	require.NoError(t, err)

	pipe2rd, pipe2wr := io.Pipe()

	go func() {
		err := convert(pipe1rd, pipe2wr, &Ignore{})
		if err != nil {
			t.Logf("convert error: %v", err)
		}
		pipe2wr.Close()
	}()

	v := Coverage{}
	dec := xml.NewDecoder(pipe2rd)
	err = dec.Decode(&v)
	require.NoError(t, err)

	require.Equal(t, "coverage", v.XMLName.Local)
	require.Len(t, v.Packages, 1)

	p := v.Packages[0]
	require.NotNil(t, p.Classes)

	// Collect methods from func_varfunc.go across all classes.
	var methods []string
	for _, c := range p.Classes {
		if c.Filename == "testdata/func_varfunc.go" {
			for _, m := range c.Methods {
				methods = append(methods, m.Name)
			}
		}
	}

	// GlobalVarFunc should be included after the fix.
	require.Contains(t, methods, "GlobalVarFunc",
		"GlobalVarFunc should be present in output")
	require.Contains(t, methods, "FuncWithLocalVarFunc",
		"Regular FuncDecl should be present")
}

// TestConvertLocalVarFuncDoubleCounting verifies that local variable
// functions declared with `var` inside a FuncDecl do not cause lines
// to be double-counted. The visitor matches both the enclosing FuncDecl
// (counting all body lines) and the inner ValueSpec, which could inflate
// line counts.
//
// See review comment on PR #25:
// "a local func value will be double counted after this PR"
func TestConvertLocalVarFuncDoubleCounting(t *testing.T) {
	pipe1rd, err := os.Open("testdata/testdata_varfunc.txt")
	require.NoError(t, err)

	pipe2rd, pipe2wr := io.Pipe()

	go func() {
		err := convert(pipe1rd, pipe2wr, &Ignore{})
		if err != nil {
			t.Logf("convert error: %v", err)
		}
		pipe2wr.Close()
	}()

	v := Coverage{}
	dec := xml.NewDecoder(pipe2rd)
	err = dec.Decode(&v)
	require.NoError(t, err)

	require.Len(t, v.Packages, 1)
	p := v.Packages[0]

	// Count all lines attributed to func_varfunc.go across all classes.
	var allLines []*Line
	for _, c := range p.Classes {
		if c.Filename == "testdata/func_varfunc.go" {
			allLines = append(allLines, c.Lines...)
		}
	}

	// Check for duplicate line numbers which indicate double-counting.
	lineNumbers := make(map[int]int)
	for _, l := range allLines {
		lineNumbers[l.Number]++
	}

	var duplicates []int
	for lineNum, count := range lineNumbers {
		if count > 1 {
			duplicates = append(duplicates, lineNum)
		}
	}

	// No line should appear more than once. If local var closures are
	// double-counted, this assertion will catch it.
	require.Empty(t, duplicates,
		"lines should not be double-counted; duplicates at: %v", duplicates)
}

// TestConvertNonFuncVarIgnored verifies that non-function package-level
// variables (e.g. `var x = "hello"`) do not produce method entries.
func TestConvertNonFuncVarIgnored(t *testing.T) {
	pipe1rd, err := os.Open("testdata/testdata_varfunc.txt")
	require.NoError(t, err)

	pipe2rd, pipe2wr := io.Pipe()

	go func() {
		err := convert(pipe1rd, pipe2wr, &Ignore{})
		if err != nil {
			t.Logf("convert error: %v", err)
		}
		pipe2wr.Close()
	}()

	v := Coverage{}
	dec := xml.NewDecoder(pipe2rd)
	err = dec.Decode(&v)
	require.NoError(t, err)

	require.Len(t, v.Packages, 1)
	p := v.Packages[0]

	var methods []string
	for _, c := range p.Classes {
		if c.Filename == "testdata/func_varfunc.go" {
			for _, m := range c.Methods {
				methods = append(methods, m.Name)
			}
		}
	}

	require.NotContains(t, methods, "NonFuncVar",
		"non-function var should not appear as a method")
}

// TestConvertShortAssignNotDoubleCounted verifies that closures assigned
// with := (AssignStmt) inside a FuncDecl are not double-counted.
func TestConvertShortAssignNotDoubleCounted(t *testing.T) {
	pipe1rd, err := os.Open("testdata/testdata_varfunc.txt")
	require.NoError(t, err)

	pipe2rd, pipe2wr := io.Pipe()

	go func() {
		err := convert(pipe1rd, pipe2wr, &Ignore{})
		if err != nil {
			t.Logf("convert error: %v", err)
		}
		pipe2wr.Close()
	}()

	v := Coverage{}
	dec := xml.NewDecoder(pipe2rd)
	err = dec.Decode(&v)
	require.NoError(t, err)

	require.Len(t, v.Packages, 1)
	p := v.Packages[0]

	// Find lines for FuncWithShortAssignClosure.
	var allLines []*Line
	for _, c := range p.Classes {
		if c.Filename == "testdata/func_varfunc.go" {
			for _, m := range c.Methods {
				if m.Name == "FuncWithShortAssignClosure" {
					allLines = append(allLines, m.Lines...)
				}
			}
		}
	}

	lineNumbers := make(map[int]int)
	for _, l := range allLines {
		lineNumbers[l.Number]++
	}

	var duplicates []int
	for lineNum, count := range lineNumbers {
		if count > 1 {
			duplicates = append(duplicates, lineNum)
		}
	}

	require.Empty(t, duplicates,
		":= closure lines should not be double-counted; duplicates at: %v", duplicates)
}

// TestConvertWithProjectDir verifies that the -path flag correctly sets the
// working directory for package resolution via packages.Config.Dir, without
// using os.Chdir.
//
// Inspired by: https://github.com/boumenot/gocover-cobertura/pull/23
func TestConvertWithProjectDir(t *testing.T) {
	// Get the absolute path to the repo root.
	absRoot, err := filepath.Abs(".")
	require.NoError(t, err)

	// Change to a temp directory so the default resolution would fail.
	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(t.TempDir()))
	defer func() { require.NoError(t, os.Chdir(origDir)) }()

	// Read testdata from the absolute path.
	data, err := os.ReadFile(filepath.Join(absRoot, "testdata", "testdata_set.txt"))
	require.NoError(t, err)

	// Without projectDir, convert produces empty output because packages.Load
	// cannot resolve the testdata packages from a temp directory.
	var bufEmpty bytes.Buffer
	err = convert(strings.NewReader(string(data)), &bufEmpty, &Ignore{})
	require.NoError(t, err)
	require.NotContains(t, bufEmpty.String(), "line-rate=\"0.1",
		"without -path, coverage data should be missing from output")

	// Re-read data (the reader was consumed).
	data, err = os.ReadFile(filepath.Join(absRoot, "testdata", "testdata_set.txt"))
	require.NoError(t, err)

	// With projectDir pointing to the original repo root, convert should
	// produce actual coverage data even though cwd is a temp directory.
	var buf bytes.Buffer
	err = convert(strings.NewReader(string(data)), &buf, &Ignore{}, absRoot)
	require.NoError(t, err)
	require.Contains(t, buf.String(), "line-rate=\"0.1",
		"with -path, coverage data should be present in output")
}

// TestConvertStrictModeReturnsErrorOnSkippedProfiles verifies that when
// strict mode is enabled, convert returns an error if any profiles are
// skipped due to missing package/module information.
func TestConvertStrictModeReturnsErrorOnSkippedProfiles(t *testing.T) {
	// A coverage profile referencing a stdlib package triggers the nil
	// Module path — these profiles get skipped with a warning.
	data := "mode: set\nfmt/print.go:1.1,1.1 1 1\n"

	var buf bytes.Buffer
	err := convert(strings.NewReader(data), &buf, &Ignore{})

	// Without strict mode, convert should succeed (profiles silently skipped).
	require.NoError(t, err, "non-strict mode should not error on skipped profiles")

	// With strict mode, convert should return an error.
	var buf2 bytes.Buffer
	err = convertStrict(strings.NewReader(data), &buf2, &Ignore{})
	require.Error(t, err, "strict mode should error when profiles are skipped")
	require.Contains(t, err.Error(), "skipped",
		"error message should indicate profiles were skipped")
}

// TestConvertStrictModePassesWhenNoSkips verifies that strict mode does
// not error when all profiles are resolved successfully.
func TestConvertStrictModePassesWhenNoSkips(t *testing.T) {
	pipe1rd, err := os.Open("testdata/testdata_set.txt")
	require.NoError(t, err)

	var buf bytes.Buffer
	err = convertStrict(pipe1rd, &buf, &Ignore{})
	require.NoError(t, err, "strict mode should pass when all profiles resolve")
	require.Contains(t, buf.String(), "coverage")
}

// TestIgnoreNonCodeLines verifies that non code lines are/are not covered, as expected.
func TestIgnoreNonCodeLines(t *testing.T) {
	tests := []struct {
		name          string
		ignoreNonCode bool
		filename      string
		totalLines    int
		coveredLines  []int
	}{
		{
			name:          "if body covered, include non-code lines",
			ignoreNonCode: false,
			filename:      "testdata/testdata_non_code_if_taken.txt",
			totalLines:    10,
			coveredLines:  []int{5, 6, 7, 8, 9, 10, 11, 17, 18, 19},
		},
		{
			name:          "if body covered, ignore non-code lines",
			ignoreNonCode: true,
			filename:      "testdata/testdata_non_code_if_taken.txt",
			totalLines:    5,
			coveredLines:  []int{5, 7, 10, 17, 19},
		},
		{
			name:          "if body not covered, include non-code lines",
			ignoreNonCode: false,
			filename:      "testdata/testdata_non_code_if_not_taken.txt",
			totalLines:    10,
			coveredLines:  []int{5, 6, 7, 17, 18, 19},
		},
		{
			name:          "if body not covered, ignore non-code lines",
			ignoreNonCode: true,
			filename:      "testdata/testdata_non_code_if_not_taken.txt",
			totalLines:    5,
			coveredLines:  []int{5, 7, 17, 19},
		},
	}

	for _, test := range tests {
		t.Run(
			test.name,
			func(t *testing.T) {
				pipe1rd, err := os.Open(test.filename)
				require.NoError(t, err)

				pipe2rd, pipe2wr := io.Pipe()

				go func() {
					err := convert(pipe1rd, pipe2wr, &Ignore{NonCodeLines: test.ignoreNonCode})
					if err != nil {
						t.Logf("convert error: %v", err)
					}
					pipe2wr.Close()
				}()

				v := Coverage{}
				dec := xml.NewDecoder(pipe2rd)
				err = dec.Decode(&v)
				require.NoError(t, err)

				require.Equal(t, "coverage", v.XMLName.Local)
				require.Len(t, v.Packages, 1)

				p := v.Packages[0]
				require.Equal(t, "github.com/boumenot/gocover-cobertura/testdata", strings.TrimRight(p.Name, "/"))
				require.NotNil(t, p.Classes)
				require.Len(t, p.Classes, 1)

				c := p.Classes[0]
				require.Equal(t, "-", c.Name)
				require.Equal(t, "testdata/func_noncodelines.go", c.Filename)
				require.NotNil(t, c.Methods)
				require.Len(t, c.Methods, 1)
				require.NotNil(t, c.Lines)
				require.Len(t, c.Lines, test.totalLines)

				hitLines := []int{}
				for _, line := range c.Lines {
					if line.Hits > 0 {
						hitLines = append(hitLines, line.Number)
					}
				}
				require.Len(t, hitLines, len(test.coveredLines))
				require.Equal(t, test.coveredLines, hitLines)
			},
		)
	}
}
