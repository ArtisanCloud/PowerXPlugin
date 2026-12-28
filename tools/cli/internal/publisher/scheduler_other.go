//go:build !linux && !darwin

package publisher

import "context"

func (*Engine) dispatch(context.Context, *Build, Plan) error {
	return failure(Unsupported, nil)
}

func RunWorker(context.Context, string, string) error {
	return failure(Unsupported, nil)
}
