// Package reasoncodes holds the check that the console words every reason code the server sends.
//
// Its test collects each module's codes and compares them with web/src/locales/reason-codes.json,
// a generated file the console's tests read to check that zh-CN, en and zh-TW all have a text for
// each code. A code added on the server without refreshing the file fails here; refresh it with
//
//	go test ./internal/reasoncodes -update
//
// and then add the texts the console's test asks for.
package reasoncodes
