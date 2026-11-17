package edge

import (
	"path"
	"regexp"
	"strings"
)

// Every JVM's process name is "java", which says nothing about what it is: Kafka, ZooKeeper, a
// database front end or an application. What it runs is the main class (or the jar) on its
// command line, after the JVM's options. Only that one word is kept; the rest of the command line,
// which may carry passwords, is never read further or sent.

// javaValueOptions are the java launcher's options whose value is the next argument.
var javaValueOptions = map[string]bool{
	"-cp": true, "-classpath": true, "--class-path": true, "-p": true, "--module-path": true,
	"--upgrade-module-path": true, "--add-modules": true, "--limit-modules": true, "--add-reads": true,
	"--add-exports": true, "--add-opens": true, "--patch-module": true, "--source": true,
	"--enable-native-access": true,
}

var (
	javaClassName = regexp.MustCompile(`^[A-Za-z_$][\w$]*(\.[A-Za-z_$][\w$]*)*$`)
	javaJarName   = regexp.MustCompile(`^[\w.+-]+\.jar$`)
)

// javaProgram is the main class a java command line runs ("kafka.Kafka"), or the base name of
// its jar ("app.jar"); "" when there is none that looks like one.
func javaProgram(args []string) string {
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-jar":
			if i+1 < len(args) && javaJarName.MatchString(path.Base(args[i+1])) {
				return path.Base(args[i+1])
			}
			return ""
		case a == "-m" || a == "--module":
			if i+1 < len(args) {
				return javaClass(args[i+1][strings.IndexByte(args[i+1], '/')+1:])
			}
			return ""
		case strings.HasPrefix(a, "--module="):
			v := strings.TrimPrefix(a, "--module=")
			return javaClass(v[strings.IndexByte(v, '/')+1:])
		case javaValueOptions[a]:
			i++
		case strings.HasPrefix(a, "-") || strings.HasPrefix(a, "@"):
		default:
			return javaClass(a)
		}
	}
	return ""
}

func javaClass(s string) string {
	if len(s) > 255 || !javaClassName.MatchString(s) {
		return ""
	}
	return s
}
