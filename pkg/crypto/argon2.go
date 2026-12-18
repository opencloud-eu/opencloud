package crypto

import "github.com/alexedwards/argon2id"

// argon2Parallelism is the number of lanes recommended by RFC 9106.
const argon2Parallelism = 4

// Argon2Params are the argon2id parameters for hashing passwords and PINs.
//
// They are argon2id.DefaultParams with a fixed parallelism: the default takes
// it from runtime.NumCPU(), which ignores container CPU limits and wraps to 0
// in a uint8 on hosts with 256 CPUs, where argon2 panics. Hashes store their
// parameters, so existing hashes still verify.
var Argon2Params = func() *argon2id.Params {
	params := *argon2id.DefaultParams
	params.Parallelism = argon2Parallelism
	return &params
}()
