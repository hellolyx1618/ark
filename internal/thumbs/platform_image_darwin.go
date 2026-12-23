//go:build darwin

package thumbs

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// macOS 自带的 ImageIO 能读 Go 标准库不支持的 HEIC/HEIF、WebP、TIFF 等格式。
// 这里直接在进程内取一张不超过 maxSide 的缩略图，不依赖本地模型 sidecar。
func decodePlatformImage(data []byte, maxSide int) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("ark/thumbs: 空的图片数据")
	}
	if maxSide <= 0 {
		maxSide = 512
	}
	if err := loadImageIO(); err != nil {
		return nil, err
	}

	sourceData := cfDataCreate(0, &data[0], len(data))
	if sourceData == 0 {
		return nil, errors.New("ark/thumbs: 创建图片数据失败")
	}
	defer cfRelease(sourceData)
	source := cgImageSourceCreateWithData(sourceData, 0)
	if source == 0 {
		return nil, errors.New("ark/thumbs: 无法识别图片格式")
	}
	defer cfRelease(source)

	pngTypeBytes := append([]byte("public.png"), 0)
	pngType := cfStringCreateWithCString(0, &pngTypeBytes[0], 0x08000100) // kCFStringEncodingUTF8
	if pngType == 0 {
		return nil, errors.New("ark/thumbs: 创建 PNG 类型失败")
	}
	defer cfRelease(pngType)

	side := int32(maxSide)
	number := cfNumberCreate(0, 3, unsafe.Pointer(&side)) // kCFNumberSInt32Type
	if number == 0 {
		return nil, errors.New("ark/thumbs: 创建缩略图尺寸失败")
	}
	defer cfRelease(number)

	keys := [3]uintptr{imageIOThumbnailFromImageAlways, imageIOThumbnailMaxPixelSize, imageIOThumbnailWithTransform}
	values := [3]uintptr{cfBooleanTrue, number, cfBooleanTrue}
	options := cfDictionaryCreate(0, unsafe.Pointer(&keys[0]), unsafe.Pointer(&values[0]), 3,
		cfTypeDictionaryKeyCallbacks, cfTypeDictionaryValueCallbacks)
	if options == 0 {
		return nil, errors.New("ark/thumbs: 创建缩略图选项失败")
	}
	defer cfRelease(options)

	image := cgImageSourceCreateThumbnailAtIndex(source, 0, options)
	if image == 0 {
		return nil, errors.New("ark/thumbs: 生成缩略图失败")
	}
	defer cfRelease(image)

	output := cfDataCreateMutable(0, 0)
	if output == 0 {
		return nil, errors.New("ark/thumbs: 创建缩略图输出失败")
	}
	defer cfRelease(output)
	destination := cgImageDestinationCreateWithData(output, pngType, 1, 0)
	if destination == 0 {
		return nil, errors.New("ark/thumbs: 创建 PNG 编码器失败")
	}
	defer cfRelease(destination)
	cgImageDestinationAddImage(destination, image, 0)
	if !cgImageDestinationFinalize(destination) {
		return nil, errors.New("ark/thumbs: 编码 PNG 失败")
	}

	length := cfDataGetLength(output)
	ptr := cfDataGetBytePtr(output)
	if length <= 0 || ptr == nil {
		return nil, errors.New("ark/thumbs: 缩略图内容为空")
	}
	return append([]byte(nil), unsafe.Slice(ptr, length)...), nil
}

var (
	imageIOLoadOnce sync.Once
	imageIOLoadErr  error

	cfRelease                 func(ref uintptr)
	cfDataCreate              func(allocator uintptr, bytes *byte, length int) uintptr
	cfDataCreateMutable       func(allocator uintptr, capacity int) uintptr
	cfDataGetBytePtr          func(data uintptr) *byte
	cfDataGetLength           func(data uintptr) int
	cfStringCreateWithCString func(allocator uintptr, str *byte, encoding uint32) uintptr
	cfNumberCreate            func(allocator uintptr, numberType int, value unsafe.Pointer) uintptr
	cfDictionaryCreate        func(allocator uintptr, keys, values unsafe.Pointer, count int, keyCallbacks, valueCallbacks uintptr) uintptr

	cgImageSourceCreateWithData         func(data, options uintptr) uintptr
	cgImageSourceCreateThumbnailAtIndex func(source uintptr, index int, options uintptr) uintptr
	cgImageDestinationCreateWithData    func(data, imageType uintptr, count int, options uintptr) uintptr
	cgImageDestinationAddImage          func(destination, image, properties uintptr)
	cgImageDestinationFinalize          func(destination uintptr) bool

	cfBooleanTrue                   uintptr
	cfTypeDictionaryKeyCallbacks    uintptr
	cfTypeDictionaryValueCallbacks  uintptr
	imageIOThumbnailFromImageAlways uintptr
	imageIOThumbnailMaxPixelSize    uintptr
	imageIOThumbnailWithTransform   uintptr
)

func loadImageIO() error {
	imageIOLoadOnce.Do(func() {
		coreFoundation, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			imageIOLoadErr = fmt.Errorf("ark/thumbs: 加载 CoreFoundation：%w", err)
			return
		}
		imageIO, err := purego.Dlopen("/System/Library/Frameworks/ImageIO.framework/ImageIO", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			imageIOLoadErr = fmt.Errorf("ark/thumbs: 加载 ImageIO：%w", err)
			return
		}
		purego.RegisterLibFunc(&cfRelease, coreFoundation, "CFRelease")
		purego.RegisterLibFunc(&cfDataCreate, coreFoundation, "CFDataCreate")
		purego.RegisterLibFunc(&cfDataCreateMutable, coreFoundation, "CFDataCreateMutable")
		purego.RegisterLibFunc(&cfDataGetBytePtr, coreFoundation, "CFDataGetBytePtr")
		purego.RegisterLibFunc(&cfDataGetLength, coreFoundation, "CFDataGetLength")
		purego.RegisterLibFunc(&cfStringCreateWithCString, coreFoundation, "CFStringCreateWithCString")
		purego.RegisterLibFunc(&cfNumberCreate, coreFoundation, "CFNumberCreate")
		purego.RegisterLibFunc(&cfDictionaryCreate, coreFoundation, "CFDictionaryCreate")
		purego.RegisterLibFunc(&cgImageSourceCreateWithData, imageIO, "CGImageSourceCreateWithData")
		purego.RegisterLibFunc(&cgImageSourceCreateThumbnailAtIndex, imageIO, "CGImageSourceCreateThumbnailAtIndex")
		purego.RegisterLibFunc(&cgImageDestinationCreateWithData, imageIO, "CGImageDestinationCreateWithData")
		purego.RegisterLibFunc(&cgImageDestinationAddImage, imageIO, "CGImageDestinationAddImage")
		purego.RegisterLibFunc(&cgImageDestinationFinalize, imageIO, "CGImageDestinationFinalize")

		if cfBooleanTrue, imageIOLoadErr = dataSymbol(coreFoundation, "kCFBooleanTrue"); imageIOLoadErr != nil {
			return
		}
		if cfTypeDictionaryKeyCallbacks, imageIOLoadErr = dataAddress(coreFoundation, "kCFTypeDictionaryKeyCallBacks"); imageIOLoadErr != nil {
			return
		}
		if cfTypeDictionaryValueCallbacks, imageIOLoadErr = dataAddress(coreFoundation, "kCFTypeDictionaryValueCallBacks"); imageIOLoadErr != nil {
			return
		}
		if imageIOThumbnailFromImageAlways, imageIOLoadErr = dataSymbol(imageIO, "kCGImageSourceCreateThumbnailFromImageAlways"); imageIOLoadErr != nil {
			return
		}
		if imageIOThumbnailMaxPixelSize, imageIOLoadErr = dataSymbol(imageIO, "kCGImageSourceThumbnailMaxPixelSize"); imageIOLoadErr != nil {
			return
		}
		if imageIOThumbnailWithTransform, imageIOLoadErr = dataSymbol(imageIO, "kCGImageSourceCreateThumbnailWithTransform"); imageIOLoadErr != nil {
			return
		}
	})
	return imageIOLoadErr
}

// dataSymbol 读一个导出为 CFStringRef/CFBooleanRef 变量的符号。
func dataSymbol(handle uintptr, name string) (uintptr, error) {
	addr, err := purego.Dlsym(handle, name)
	if err != nil {
		return 0, fmt.Errorf("ark/thumbs: 找不到符号 %s：%w", name, err)
	}
	return **(**uintptr)(unsafe.Pointer(&addr)), nil
}

// dataAddress 返回一个导出结构体符号本身的地址。
func dataAddress(handle uintptr, name string) (uintptr, error) {
	addr, err := purego.Dlsym(handle, name)
	if err != nil {
		return 0, fmt.Errorf("ark/thumbs: 找不到符号 %s：%w", name, err)
	}
	return addr, nil
}
