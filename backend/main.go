// Command alertengine is the alert engine: an HTTP API for rules and alerts,
// and the workers that evaluate the rules against Twelve Data.
package main

import "alertengine/cmd"

func main() {
	cmd.Execute()
}
