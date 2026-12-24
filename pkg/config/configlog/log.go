package configlog

import (
	"fmt"
)

// Error logs the error
func Error(err error) {
	if err != nil {
		fmt.Printf("%v\n", err)
	}
}

// ReturnError logs the error and returns it unchanged
func ReturnError(err error) error {
	if err != nil {
		fmt.Printf("%v\n", err)
	}
	return err
}
