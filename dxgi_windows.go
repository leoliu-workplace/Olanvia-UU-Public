//go:build windows && panellab

package main

import (
	"runtime"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// FFmpeg's ddagrab output_idx is relative to one DXGI adapter. It is not
// the index in EnumDisplayMonitors, nor a number from a DISPLAY device name.
var (
	createDXGIFactory1 = windows.NewLazySystemDLL("dxgi.dll").NewProc("CreateDXGIFactory1")
	threadDPIContext   = user32.NewProc("GetThreadDpiAwarenessContext")
	dpiAwareness       = user32.NewProc("GetAwarenessFromDpiAwarenessContext")
)

// ABI from dxgi.h. IDXGIFactory::EnumAdapters and IDXGIAdapter::EnumOutputs
// both occupy slot 7. Each successful enumeration returns one owned reference.
type dxgiObject struct{ vtbl *[14]uintptr }

type dxgiAdapterDesc struct {
	Description                             [128]uint16
	VendorID, DeviceID, SubSysID, Revision  uint32
	DedicatedVideo, DedicatedSystem, Shared uintptr
	LUID                                    windows.LUID
}

type dxgiOutputDesc struct {
	Name               [32]uint16
	Bounds             [4]int32
	Attached, Rotation uint32
	Monitor            uintptr
}

func (o *dxgiObject) release() {
	syscall.SyscallN(o.vtbl[2], uintptr(unsafe.Pointer(o))) // IUnknown::Release
}

func (o *dxgiObject) enumerate(index uintptr) (*dxgiObject, uint32) {
	var item *dxgiObject
	hr, _, _ := syscall.SyscallN(o.vtbl[7], uintptr(unsafe.Pointer(o)), index, uintptr(unsafe.Pointer(&item)))
	return item, uint32(hr)
}

func (a *dxgiObject) outputs() ([]dxgiOutputDesc, bool) {
	const notFound = 0x887a0002 // DXGI_ERROR_NOT_FOUND ends enumeration.
	var list []dxgiOutputDesc
	for i := uintptr(0); ; i++ {
		out, hr := a.enumerate(i)
		if hr == notFound {
			return list, true
		}
		if hr != 0 || out == nil {
			return nil, false
		}
		var desc dxgiOutputDesc
		result, _, _ := syscall.SyscallN(out.vtbl[7], uintptr(unsafe.Pointer(out)), uintptr(unsafe.Pointer(&desc))) // IDXGIOutput::GetDesc
		out.release()
		if uint32(result) != 0 {
			return nil, false
		}
		list = append(list, desc)
	}
}

func matchDXGIOutput(p Panel, outputs []dxgiOutputDesc) (int, bool) {
	index := -1
	for i, d := range outputs {
		if d.Monitor == 0 || strconv.FormatUint(uint64(d.Monitor), 10) != p.ID {
			continue
		}
		b := d.Bounds
		// Desktop Duplication delivers unrotated surfaces. This path does
		// not rotate them, so use the existing fallback on portrait monitors.
		if index >= 0 || d.Attached == 0 || d.Rotation != 1 || p.Width <= 0 || p.Height <= 0 ||
			int(b[0]) != p.Left || int(b[1]) != p.Top ||
			int64(b[2])-int64(b[0]) != int64(p.Width) || int64(b[3])-int64(b[1]) != int64(p.Height) {
			return 0, false
		}
		index = i
	}
	if index < 0 {
		return 0, false
	}
	return index, true
}

func intelOutputIndex(p Panel) (int, bool) {
	// Must match FFmpeg's d3d11va=igpu:,vendor_id=0x8086 selection.
	return firstVendorOutputIndex(p, 0x8086)
}

func firstVendorOutputIndex(p Panel, vendor uint32) (int, bool) {
	if createDXGIFactory1.Find() != nil || threadDPIContext.Find() != nil || dpiAwareness.Find() != nil {
		return 0, false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// The process requests per-monitor awareness at startup. Do not change
	// thread settings or compare potentially DPI-virtualized coordinates.
	context, _, _ := threadDPIContext.Call()
	aware, _, _ := dpiAwareness.Call(context)
	if context == 0 || aware != 2 {
		return 0, false
	}
	iid := windows.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	var factory *dxgiObject
	result, _, _ := createDXGIFactory1.Call(uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&factory)))
	if uint32(result) != 0 || factory == nil {
		return 0, false
	}
	defer factory.release()
	for i := uintptr(0); ; i++ {
		a, hr := factory.enumerate(i)
		if hr != 0 || a == nil {
			return 0, false
		}
		var desc dxgiAdapterDesc
		result, _, _ := syscall.SyscallN(a.vtbl[8], uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(&desc))) // IDXGIAdapter::GetDesc
		if uint32(result) != 0 {
			a.release()
			return 0, false
		}
		if desc.VendorID != vendor {
			a.release()
			continue
		}
		// Never search subsequent adapters of the same vendor. Their output
		// indexes refer to a different device, even on hybrid GPU systems.
		outputs, ok := a.outputs()
		a.release()
		if !ok {
			return 0, false
		}
		index, ok := matchDXGIOutput(p, outputs)
		if !ok {
			return 0, false
		}
		d := outputs[index]
		mi := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
		valid, _, _ := monitorInfoW.Call(d.Monitor, uintptr(unsafe.Pointer(&mi)))
		current, _, _ := syscall.SyscallN(factory.vtbl[13], uintptr(unsafe.Pointer(factory))) // IDXGIFactory1::IsCurrent
		if valid == 0 || current == 0 || mi.Bounds != d.Bounds || (mi.Flags&1 != 0) != p.Primary ||
			d.Name[0] == 0 || windows.UTF16ToString(mi.Device[:]) != windows.UTF16ToString(d.Name[:]) {
			return 0, false
		}
		return index, true
	}
}
