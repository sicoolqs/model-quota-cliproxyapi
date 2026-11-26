// Command secretbox encrypts or decrypts plugin configuration secrets with the
// CPA_PLUGIN_SECRET_KEY environment variable.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/ZRZ-0805/cpa-plugin-model-quota/internal/secretbox"
)

func main() {
	flag.Parse()
	action := flag.Arg(0)
	if action != "encrypt" && action != "decrypt" {
		fmt.Fprintln(os.Stderr, "usage: secretbox encrypt|decrypt < plaintext-or-ciphertext")
		fmt.Fprintf(os.Stderr, "key: %s\n", secretbox.EnvKey)
		os.Exit(2)
	}
	key, err := secretbox.KeyFromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read stdin")
		os.Exit(2)
	}
	value := string(input)
	switch action {
	case "encrypt":
		result, err := secretbox.Encrypt(value, key)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(result)
	case "decrypt":
		result, err := secretbox.Decrypt(value, key)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(result)
	}
}
