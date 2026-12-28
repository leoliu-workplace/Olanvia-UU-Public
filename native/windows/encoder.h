#pragma once
// This child process talks only over inherited handles. The DX11 device is
// shared by WGC, the NV12 scaler and the driver's hardware AVC encoder.
#include <windows.h>
#include <d3d11_4.h>
#include <dxgi1_3.h>
#include <winrt/base.h>
#pragma warning(push)
#pragma warning(disable:4201)  // oneVPL uses anonymous structs for its C ABI.
#include <vpl/mfxvideo.h>
#include <vpl/mfxdispatcher.h>
#include <vpl/mfxmemory.h>
#pragma warning(pop)
#include <algorithm>
#include <chrono>
#include <memory>
#include <cstdint>
#include <cstdio>
#include <stdexcept>
#include <string>
#include <vector>

namespace olanvia {
using winrt::com_ptr;
using winrt::check_hresult;

inline int64_t now100ns() {
    LARGE_INTEGER t{};
    static const int64_t freq = []() {
        LARGE_INTEGER f{};
        QueryPerformanceFrequency(&f);
        return f.QuadPart;
    }();
    QueryPerformanceCounter(&t);
    return t.QuadPart / freq * 10000000 + (t.QuadPart % freq) * 10000000 / freq;
}
inline void checkVpl(mfxStatus status, const char* stage) {
    if (status < 0 || status == MFX_WRN_PARTIAL_ACCELERATION)
        throw std::runtime_error(std::string(stage) + " status " + std::to_string(status));
}
struct Vpl {
    HMODULE dll = LoadLibraryExW(L"libvpl.dll", nullptr, LOAD_LIBRARY_SEARCH_SYSTEM32);
    template<class T> T symbol(const char* name) {
        auto p = dll ? GetProcAddress(dll, name) : nullptr;
        if (!p) throw std::runtime_error(std::string("missing system oneVPL export ") + name);
        T entry;
        static_assert(sizeof(entry) == sizeof(p));
        memcpy(&entry, &p, sizeof(entry));
        return entry;
    }
#define VPL_EXPORT(fn) decltype(&::fn) fn = symbol<decltype(&::fn)>(#fn)
    VPL_EXPORT(MFXLoad);
    VPL_EXPORT(MFXUnload);
    VPL_EXPORT(MFXCreateConfig);
    VPL_EXPORT(MFXSetConfigFilterProperty);
    VPL_EXPORT(MFXCreateSession);
    VPL_EXPORT(MFXClose);
    VPL_EXPORT(MFXVideoCORE_SetHandle);
    VPL_EXPORT(MFXVideoCORE_SyncOperation);
    VPL_EXPORT(MFXVideoENCODE_Init);
    VPL_EXPORT(MFXVideoENCODE_GetVideoParam);
    VPL_EXPORT(MFXVideoENCODE_Reset);
    VPL_EXPORT(MFXMemory_GetSurfaceForEncode);
    VPL_EXPORT(MFXVideoENCODE_EncodeFrameAsync);
    VPL_EXPORT(MFXVideoENCODE_Close);
#undef VPL_EXPORT
    mfxLoader loader = nullptr;
    mfxSession session = nullptr;
    void filter(const char* prop, uint32_t value) {
        auto conf = MFXCreateConfig(loader);
        if (!conf) throw std::runtime_error("MFXCreateConfig");
        mfxVariant v{};
        v.Type = MFX_VARIANT_TYPE_U32;
        v.Data.U32 = value;
        checkVpl(MFXSetConfigFilterProperty(conf,reinterpret_cast<const mfxU8*>(prop),v),prop);
    }
    mfxStatus create(bool fast) {
        loader = MFXLoad();
        if (!loader) throw std::runtime_error("MFXLoad");
        filter("mfxImplDescription.Impl", MFX_IMPL_TYPE_HARDWARE);
        filter("mfxImplDescription.AccelerationMode", MFX_ACCEL_MODE_VIA_D3D11);
        filter("mfxImplDescription.VendorID", 0x8086);
        if (fast) {
            // The dispatcher only takes its low-latency initialization path
            // when all four properties match. Older dispatchers may lack it.
            auto conf=MFXCreateConfig(loader);
            if (!conf) return MFX_ERR_UNSUPPORTED;
            static char name[]="mfx-gen";
            mfxVariant v{};
            v.Type=MFX_VARIANT_TYPE_PTR;
            v.Data.Ptr=name;
            auto status=MFXSetConfigFilterProperty(conf,
                reinterpret_cast<const mfxU8*>("mfxImplDescription.ImplName"),v);
            if (status!=MFX_ERR_NONE) return status;
        }
        return MFXCreateSession(loader,0,&session);
    }
    void init(ID3D11Device* gpu) {
        if (create(true)!=MFX_ERR_NONE || !session) {
            if (session) {MFXClose(session);session=nullptr;}
            MFXUnload(loader);
            loader=nullptr;
            checkVpl(create(false),"MFXCreateSession");
        }
        if (!session) throw std::runtime_error("no QSV session");
        checkVpl(MFXVideoCORE_SetHandle(session, MFX_HANDLE_D3D11_DEVICE, gpu),"bind GPU");
    }
    ~Vpl() {
        if (session) {
            MFXVideoENCODE_Close(session);
            MFXClose(session);
        }
        if (loader) MFXUnload(loader);
        if (dll) FreeLibrary(dll);
    }
};

struct Device {
    com_ptr<ID3D11Device> gpu;
    com_ptr<ID3D11DeviceContext> context;
    Device() {
        com_ptr<IDXGIFactory1> factory;
        check_hresult(CreateDXGIFactory1(__uuidof(IDXGIFactory1),factory.put_void()));
        com_ptr<IDXGIAdapter1> adapter;
        for (UINT i=0;;++i) {
            if (factory->EnumAdapters1(i,adapter.put())!=S_OK)
                throw std::runtime_error("no Intel hardware adapter");
            DXGI_ADAPTER_DESC1 d{};
            check_hresult(adapter->GetDesc1(&d));
            if (d.VendorId==0x8086 && !(d.Flags & DXGI_ADAPTER_FLAG_SOFTWARE)) break;
            adapter=nullptr;
        }
        check_hresult(D3D11CreateDevice(adapter.get(),D3D_DRIVER_TYPE_UNKNOWN,nullptr,
            D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT,
            nullptr,0,D3D11_SDK_VERSION,gpu.put(),nullptr,context.put()));
        // WGC and oneVPL can both submit work from private driver threads.
        context.as<ID3D11Multithread>()->SetMultithreadProtected(TRUE);
    }
    com_ptr<ID3D11Texture2D> texture(UINT w, UINT h, DXGI_FORMAT format, UINT bind) const {
        D3D11_TEXTURE2D_DESC d{};
        d.Width=w; d.Height=h; d.Format=format;
        d.SampleDesc.Count=1; d.MipLevels=1; d.ArraySize=1;
        d.BindFlags=bind;
        com_ptr<ID3D11Texture2D> result;
        check_hresult(gpu->CreateTexture2D(&d,nullptr,result.put()));
        return result;
    }
};

class Scaler {
    Device& dev;
    com_ptr<ID3D11VideoDevice> video;
    com_ptr<ID3D11VideoContext> vc;
    com_ptr<ID3D11VideoProcessorEnumerator> caps;
    com_ptr<ID3D11VideoProcessor> vp;
    com_ptr<ID3D11VideoProcessorOutputView> out;
    com_ptr<ID3D11Texture2D> cached;
    UINT iw,ih;
public:
    Scaler(Device& d,UINT sw,UINT sh,UINT w,UINT h,UINT fps):dev(d),iw(sw),ih(sh) {
        video=d.gpu.as<ID3D11VideoDevice>();
        vc=d.context.as<ID3D11VideoContext>();
        D3D11_VIDEO_PROCESSOR_CONTENT_DESC cfg{};
        cfg.InputFrameFormat=D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;
        cfg.InputWidth=sw; cfg.InputHeight=sh;
        cfg.OutputWidth=w; cfg.OutputHeight=h;
        cfg.InputFrameRate=cfg.OutputFrameRate={fps,1};
        cfg.Usage=D3D11_VIDEO_USAGE_OPTIMAL_SPEED;
        check_hresult(video->CreateVideoProcessorEnumerator(&cfg,caps.put()));
        check_hresult(video->CreateVideoProcessor(caps.get(),0,vp.put()));
        cached=d.texture((w+15)&~15u,(h+15)&~15u,DXGI_FORMAT_NV12,D3D11_BIND_RENDER_TARGET);
        D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC od{};
        od.ViewDimension=D3D11_VPOV_DIMENSION_TEXTURE2D;
        check_hresult(video->CreateVideoProcessorOutputView(cached.get(),caps.get(),&od,out.put()));
        RECT src{0,0,LONG(sw),LONG(sh)}, dst{0,0,LONG(w),LONG(h)};
        vc->VideoProcessorSetStreamFrameFormat(vp.get(),0,D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE);
        vc->VideoProcessorSetStreamAutoProcessingMode(vp.get(),0,FALSE);
        vc->VideoProcessorSetStreamSourceRect(vp.get(),0,TRUE,&src);
        vc->VideoProcessorSetStreamDestRect(vp.get(),0,TRUE,&dst);
        vc->VideoProcessorSetOutputTargetRect(vp.get(),TRUE,&dst);
        auto c=vc.as<ID3D11VideoContext1>();
        c->VideoProcessorSetStreamColorSpace1(vp.get(),0,DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709);
        c->VideoProcessorSetOutputColorSpace1(vp.get(),DXGI_COLOR_SPACE_YCBCR_STUDIO_G22_LEFT_P709);
    }
    void convert(ID3D11Texture2D* tex) {
        D3D11_TEXTURE2D_DESC d{};
        tex->GetDesc(&d);
        if (d.Width!=iw || d.Height!=ih || d.Format!=DXGI_FORMAT_B8G8R8A8_UNORM)
            throw std::runtime_error("capture size changed");
        D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC id{};
        id.ViewDimension=D3D11_VPIV_DIMENSION_TEXTURE2D;
        com_ptr<ID3D11VideoProcessorInputView> in;
        check_hresult(video->CreateVideoProcessorInputView(tex,caps.get(),&id,in.put()));
        D3D11_VIDEO_PROCESSOR_STREAM stream{};
        stream.Enable=TRUE;
        stream.pInputSurface=in.get();
        check_hresult(vc->VideoProcessorBlt(vp.get(),out.get(),0,1,&stream));
    }
    ID3D11Texture2D* latest() const {return cached.get();}
};

class Encoder {
    Device& dev;
    Vpl api;
    mfxVideoParam par{};
    mfxExtCodingOption2 op2{};
    mfxExtCodingOption3 op3{};
    mfxExtVideoSignalInfo color{};
    mfxExtBuffer* options[3]={&op2.Header,&op3.Header,&color.Header};
    // A contiguous output buffer is required by oneVPL. Let Windows zero
    // pages on demand instead of touching all four MiB for every session.
    static constexpr mfxU32 maxBytes=4u<<20;
    struct ReleaseBits {
        void operator()(mfxU8* p) const noexcept { VirtualFree(p,0,MEM_RELEASE); }
    };
    std::unique_ptr<mfxU8,ReleaseBits> bits{static_cast<mfxU8*>(
        VirtualAlloc(nullptr,maxBytes,MEM_COMMIT|MEM_RESERVE,PAGE_READWRITE))};
    int ceiling;
    void setRate(int mbps) {
        const int k=mbps*1000;
        const int scale=std::max<int>(1,par.mfx.BRCParamMultiplier);
        par.mfx.TargetKbps=mfxU16(k/2/scale);
        par.mfx.MaxKbps=mfxU16(k/scale);
        if (!par.mfx.BufferSizeInKB) {
            par.mfx.BufferSizeInKB=mfxU16(std::max(48,k/64)/scale);
            par.mfx.InitialDelayInKB=par.mfx.BufferSizeInKB/2;
        }
    }
public:
    int currentRate;
    Encoder(Device& device,int w,int h,int fps,int mbps):dev(device),ceiling(mbps),currentRate(mbps) {
        if (!bits) throw std::bad_alloc();
        api.init(dev.gpu.get());
        par.IOPattern=MFX_IOPATTERN_IN_VIDEO_MEMORY;
        par.AsyncDepth=1;
        auto& e=par.mfx;
        e.CodecId=MFX_CODEC_AVC;
        e.CodecProfile=MFX_PROFILE_AVC_HIGH;
        e.TargetUsage=MFX_TARGETUSAGE_BEST_SPEED;
        e.LowPower=MFX_CODINGOPTION_ON;
        e.GopRefDist=1;
        e.GopPicSize=mfxU16(fps*3);
        e.NumRefFrame=1;
        e.IdrInterval=0;
        e.RateControlMethod=MFX_RATECONTROL_VBR;
        e.BRCParamMultiplier=mbps>60?2:1;
        setRate(mbps);
        auto& f=e.FrameInfo;
        f.FourCC=MFX_FOURCC_NV12;
        f.ChromaFormat=MFX_CHROMAFORMAT_YUV420;
        f.PicStruct=MFX_PICSTRUCT_PROGRESSIVE;
        f.Width=mfxU16((w+15)&~15); f.Height=mfxU16((h+15)&~15);
        f.CropW=mfxU16(w); f.CropH=mfxU16(h);
        f.FrameRateExtN=fps; f.FrameRateExtD=1;
        op2.Header={MFX_EXTBUFF_CODING_OPTION2,sizeof(op2)};
        op2.RepeatPPS=MFX_CODINGOPTION_ON;
        op3.Header={MFX_EXTBUFF_CODING_OPTION3,sizeof(op3)};
        // Leave headroom below the chosen limit for refills and IDRs.
        op3.LowDelayBRC=MFX_CODINGOPTION_OFF;
        color.Header={MFX_EXTBUFF_VIDEO_SIGNAL_INFO,sizeof(color)};
        color.ColourDescriptionPresent=1;
        color.ColourPrimaries=1;
        color.TransferCharacteristics=1;
        color.MatrixCoefficients=1;
        color.VideoFormat=5;
        par.ExtParam=options;
        par.NumExtParam=3;
        checkVpl(api.MFXVideoENCODE_Init(api.session,&par),"QSV AVC init");
    }
    bool rateChangeDue(int request, int64_t elapsed100ns) const {
        // Only the host's RTCP path can send decreases this close together.
        // Never speed up increases or repeat an already applied command.
        return request!=currentRate && elapsed100ns>=(request<currentRate ? 4800000LL : 10000000LL);
    }
    bool changeRate(int mbps) {
        if (mbps==currentRate || mbps<2 || mbps>ceiling) return false;
        checkVpl(api.MFXVideoENCODE_GetVideoParam(api.session,&par),"query running AVC parameters");
        setRate(mbps);
        auto status=api.MFXVideoENCODE_Reset(api.session,&par);
        if (status<0) {
            fprintf(stderr,"QSV bitrate reset status %d\n",int(status));
            setRate(currentRate);
            return false;
        }
        currentRate=mbps;
        return true;
    }

    struct Result {const uint8_t* data; uint32_t length; bool key;};
    Result encode(ID3D11Texture2D* latest, uint64_t timestamp, bool key) {
        mfxFrameSurface1* frame=nullptr;
        checkVpl(api.MFXMemory_GetSurfaceForEncode(api.session,&frame),"QSV surface");
        struct FrameRelease {
            mfxFrameSurface1* f;
            ~FrameRelease(){f->FrameInterface->Release(f);}
        } release{frame};
        mfxHDL resource=nullptr;
        mfxResourceType type{};
        checkVpl(frame->FrameInterface->GetNativeHandle(frame,&resource,&type),"QSV texture");
        if (type!=MFX_RESOURCE_DX11_TEXTURE || !resource) throw std::runtime_error("non-DX11 QSV");
        auto tex=static_cast<ID3D11Texture2D*>(resource);
        D3D11_TEXTURE2D_DESC dst{},src{};
        tex->GetDesc(&dst);
        latest->GetDesc(&src);
        if (dst.ArraySize!=1 || dst.Width<src.Width || dst.Height<src.Height || dst.Format!=src.Format)
            throw std::runtime_error("unexpected QSV texture");
        dev.context->CopySubresourceRegion(tex,0,0,0,0,latest,0,nullptr);
        frame->Data.TimeStamp=timestamp;
        mfxEncodeCtrl ctrl{};
        if (key) ctrl.FrameType=MFX_FRAMETYPE_I | MFX_FRAMETYPE_REF | MFX_FRAMETYPE_IDR;
        mfxBitstream bs{};
        bs.Data=bits.get();
        bs.MaxLength=maxBytes;
        mfxSyncPoint sync=nullptr;
        for(int attempt=0;attempt<10;++attempt) {
            auto rc=api.MFXVideoENCODE_EncodeFrameAsync(api.session,&ctrl,frame,&bs,&sync);
            if (rc==MFX_WRN_DEVICE_BUSY){Sleep(1);continue;}
            checkVpl(rc,"QSV encode");
            break;
        }
        if (!sync) throw std::runtime_error("QSV stalled");
        auto rc=api.MFXVideoCORE_SyncOperation(api.session,sync,450);
        checkVpl(rc,"QSV sync");
        if (rc==MFX_WRN_IN_EXECUTION || !bs.DataLength || bs.DataOffset>bs.MaxLength || bs.DataLength>bs.MaxLength-bs.DataOffset)
            throw std::runtime_error("no complete encoded picture");
        return {bs.Data+bs.DataOffset,bs.DataLength,(bs.FrameType&MFX_FRAMETYPE_IDR)!=0};
    }
};
} // namespace olanvia
