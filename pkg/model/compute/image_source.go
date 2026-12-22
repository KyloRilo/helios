package compute

import "fmt"

type ImageSourceMode string

const (
	ImageSourceBuild ImageSourceMode = "build"
	ImageSourcePull  ImageSourceMode = "pull"
)

func ImageSourceModeFor(image string, buildContext *Context) (ImageSourceMode, error) {
	switch {
	case image != "" && buildContext != nil:
		return "", fmt.Errorf("image and build context are mutually exclusive")
	case image == "" && buildContext == nil:
		return "", fmt.Errorf("either image or build context is required")
	case buildContext != nil:
		return ImageSourceBuild, nil
	default:
		return ImageSourcePull, nil
	}
}

func ValidateImageSource(image string, buildContext *Context) error {
	_, err := ImageSourceModeFor(image, buildContext)
	return err
}
