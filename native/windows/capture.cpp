#include "encoder.h"
#include <winrt/Windows.Foundation.h>
#include <winrt/Windows.Graphics.Capture.h>
#include <winrt/Windows.Graphics.DirectX.Direct3D11.h>
#include <windows.graphics.capture.interop.h>
#include <windows.graphics.directx.direct3d11.interop.h>
#include <atomic>
#include <memory>

using namespace olanvia;
namespace wc = winrt::Windows::Graphics::Capture;
namespace dx = winrt::Windows::Graphics::DirectX;
namespace interop = ::Windows::Graphics::DirectX::Direct3D11;

namespace {
// --self-test exercises the same GPU, NV12 path, reference-frame policy,
// bitrate changes and forced refresh without creating a capture session.
void synthetic() {
    auto start=now100ns();
    Device d;
    auto deviceReady=now100ns();
    Scaler scale(d,1920,1080,1554,1080,60);
    auto scalerReady=now100ns();
    Encoder enc(d,1554,1080,60,12);
    auto input=d.texture(1920,1080,DXGI_FORMAT_B8G8R8A8_UNORM,D3D11_BIND_RENDER_TARGET);
    auto initialized=now100ns();
    com_ptr<ID3D11RenderTargetView> rtv;
    check_hresult(d.gpu->CreateRenderTargetView(input.get(),nullptr,rtv.put()));
    uint64_t bytes=0;
    std::vector<int> samples;
    int keys=0, updates=0;
    for(int i=0;i<160;i++){
        if (i==60 || i==120) updates+=enc.changeRate(i==60?5:12);
        const float tone=(i%32)/32.f;
        const float color[4]={tone,1.f-tone,0.24f,1.f};
        d.context->ClearRenderTargetView(rtv.get(),color);
        auto begin=now100ns();
        scale.convert(input.get());
        auto b=enc.encode(scale.latest(),uint64_t(i)*1500,i%40==0 || i==60);
        if (b.length<4 || b.data[0] || b.data[1] || (b.data[2]!=1 && (b.data[2] || b.data[3]!=1)))
            throw std::runtime_error("bad Annex B sample");
        keys+=b.key;
        bytes+=b.length;
        if (i>8) samples.push_back(int((now100ns()-begin)/10));
    }
    std::sort(samples.begin(),samples.end());
    printf("D3D11 %.1f ms, scaler %.1f ms, oneVPL %.1f ms\n",
        (deviceReady-start)/10000.,(scalerReady-deviceReady)/10000.,(initialized-scalerReady)/10000.);
    printf("QSV self-test: init %.1f ms, 160 encoded, %llu bytes, %d IDRs, %d/2 rate changes, GPU path p50/95/max %.2f/%.2f/%.2f ms\n",
        (initialized-start)/10000.0,static_cast<unsigned long long>(bytes),keys,updates,
        samples[samples.size()/2]/1000.,samples[samples.size()*95/100]/1000.,samples.back()/1000.);
    if (keys<5 || updates!=2) throw std::runtime_error("keyframe/bitrate control");
}
}

namespace {
struct Display {
    HMONITOR id;
    LONG left,top;
    int width,height;
    bool primary;
    bool refreshLimited(int fps) const {
        MONITORINFOEXW m{};
        m.cbSize=sizeof(m);
        DEVMODEW mode{};
        mode.dmSize=sizeof(mode);
        return GetMonitorInfoW(id,&m) && EnumDisplaySettingsW(m.szDevice,ENUM_CURRENT_SETTINGS,&mode) &&
            mode.dmDisplayFrequency>=24 && mode.dmDisplayFrequency<=static_cast<DWORD>(fps);
    }
    bool valid() const {
        MONITORINFO monitor{};
        monitor.cbSize=sizeof(monitor);
        if (!GetMonitorInfoW(id,&monitor)) return false;
        const auto& r=monitor.rcMonitor;
        return r.left==left && r.top==top && r.right-r.left==width && r.bottom-r.top==height &&
            bool(monitor.dwFlags & MONITORINFOF_PRIMARY)==primary;
    }
};
bool userDesktop() {
    // Do not replay a previously cached frame onto a different input desktop.
    HDESK desk=OpenInputDesktop(0,FALSE,DESKTOP_READOBJECTS);
    if (!desk) return false;
    wchar_t name[96]{}, own[96]{};
    DWORD size{};
    bool ok=GetUserObjectInformationW(desk,UOI_NAME,name,sizeof(name),&size) &&
        GetUserObjectInformationW(GetThreadDesktop(GetCurrentThreadId()),UOI_NAME,own,sizeof(own),&size) &&
        !wcscmp(name,own);
    CloseDesktop(desk);
    return ok;
}
void writeAll(const void* data,DWORD size) {
    auto ptr=static_cast<const uint8_t*>(data);
    while(size>0) {
        DWORD sent{};
        if (!WriteFile(GetStdHandle(STD_OUTPUT_HANDLE),ptr,size,&sent,nullptr) || !sent)
            throw std::runtime_error("output closed");
        ptr+=sent;
        size-=sent;
    }
}
struct Signal {
    winrt::handle event{CreateEventW(nullptr,FALSE,FALSE,nullptr)};
    std::atomic_bool closed{false};
};
struct Grabber {
    std::shared_ptr<Signal> sig=std::make_shared<Signal>();
    wc::GraphicsCaptureItem item{nullptr};
    wc::Direct3D11CaptureFramePool pool{nullptr};
    wc::GraphicsCaptureSession session{nullptr};
    void start(Device& d,const Display& display,bool cursor) {
        auto factory=winrt::get_activation_factory<wc::GraphicsCaptureItem,IGraphicsCaptureItemInterop>();
        check_hresult(factory->CreateForMonitor(display.id,winrt::guid_of<wc::GraphicsCaptureItem>(),winrt::put_abi(item)));
        auto size=item.Size();
        if (!sig->event || size.Width!=display.width || size.Height!=display.height)
            throw std::runtime_error("unexpected capture item");
        com_ptr<IInspectable> out;
        check_hresult(CreateDirect3D11DeviceFromDXGIDevice(d.gpu.as<IDXGIDevice>().get(),out.put()));
        auto source=out.as<dx::Direct3D11::IDirect3DDevice>();
        pool=wc::Direct3D11CaptureFramePool::CreateFreeThreaded(source,
            dx::DirectXPixelFormat::B8G8R8A8UIntNormalized,2,size);
        const auto state=sig;
        item.Closed([state](auto&&,auto&&) noexcept {
            state->closed=true;
            SetEvent(state->event.get());
        });
        pool.FrameArrived([state](auto&&,auto&&) noexcept {SetEvent(state->event.get());});
        session=pool.CreateCaptureSession(item);
        session.IsCursorCaptureEnabled(cursor);
        // A compositor sampling just below its default interval may skip a
        // whole refresh. Let WGC report changes early; our own deadline
        // still enforces the negotiated FPS and bounds the encoder load.
        if (auto timing=session.try_as<wc::IGraphicsCaptureSession5>()) {
            try {timing.MinUpdateInterval(std::chrono::milliseconds(4));}
            catch (const winrt::hresult_error&) { /* Older DWM, keep its default. */ }
        }
        session.StartCapture();
    }
    ~Grabber() noexcept {
        try {if (session) session.Close();} catch (...) {}
        try {if (pool) pool.Close();} catch (...) {}
    }
};
bool commands(bool& refresh,int& rate) {
    HANDLE h=GetStdHandle(STD_INPUT_HANDLE);
    DWORD bytes{};
    if (!PeekNamedPipe(h,nullptr,0,nullptr,&bytes,nullptr)) return false;
    if (bytes) {
        uint8_t cmd[32]{};
        DWORD n{};
        if (!ReadFile(h,cmd,std::min<DWORD>(bytes,sizeof(cmd)),&n,nullptr) || !n) return false;
        for (DWORD i=0;i<n;++i) {
            if (!cmd[i]) refresh=true;
            else if (cmd[i]>=2 && cmd[i]<=100) rate=cmd[i];
        }
    }
    return true;
}
int run(const Display& screen,int w,int h,int fps,int mbps,bool cursor) {
    if (!screen.valid() || !userDesktop()) return 3;
    Device device;
    Scaler scale(device,screen.width,screen.height,w,h,fps);
    Encoder enc(device,w,h,fps,mbps);
    Grabber capture;
    capture.start(device,screen,cursor);
    const int64_t interval=10000000/fps;
    // A matching compositor already limits the stream. Allow one frame of
    // clock phase error without accumulating credit while idle. A 120 Hz
    // desktop requested at 60 fps still needs the stricter rate limiter.
    const bool matched=screen.refreshLimited(fps);
    const int64_t slack=matched?interval:std::min<int64_t>(interval/5,24000);
    int64_t fetched=0,lastContent=0;
    winrt::handle deadlineTimer{CreateWaitableTimerExW(nullptr,nullptr,CREATE_WAITABLE_TIMER_HIGH_RESOLUTION,
                                                      TIMER_MODIFY_STATE|SYNCHRONIZE)};
    const int64_t start=now100ns();
    int64_t deadline=start,checkScreen=start,lastIdr=0,lastPts=-1,lastSent=0,lastRate=0,refreshAt=0;
    unsigned count=0,skipped=0;
    bool force=false,tail=false;
    int requested=mbps;
    wc::Direct3D11CaptureFrame pending{nullptr};
    for (;;) {
        if (!commands(force,requested)) return 0;
        auto now=now100ns();
        if (capture.sig->closed) return 3;
        if (now>=checkScreen) {
            if (!screen.valid() || !userDesktop()) return 3;
            checkScreen=now+1500000;
        }
        // Release old surfaces quickly. The last available frame wins even
        // if more than one update arrived while the driver was encoding.
        for(int i=0;i<4;++i) {
            auto next=capture.pool.TryGetNextFrame();
            if (!next) break;
            if (pending) {pending.Close();++skipped;}
            pending=std::move(next);
            fetched=now100ns();
        }
        if (enc.rateChangeDue(requested,now-lastRate)) {
            lastRate=now;
            if (enc.changeRate(requested)) force=true;
            requested=enc.currentRate;
        }
        const bool refresh=force && now-lastIdr>=1800000;
        // Accept a compositor tick slightly ahead of the ideal cadence.
        // Deadlines advance on the original clock, not by arrival + period.
        const int64_t ready=matched?std::max(deadline-slack,lastContent+interval/3):deadline-slack;
        bool content=pending && (count==0 || now>=ready || refresh);
        if (!content && (!count || (!refresh && now<refreshAt))) {
            if (!count && now-start>25000000) throw std::runtime_error("no WGC surface");
            int64_t wait=120000;
            // Use the same eligibility point as the content decision above.
            // Waiting to the nominal deadline adds a full slack interval
            // on a 120/144 Hz source negotiated at 60 FPS.
            if (pending) wait=std::min(wait,ready-now);
            if (count) wait=std::min(wait,refreshAt-now);
            if (deadlineTimer && pending) {
                LARGE_INTEGER due{};
                due.QuadPart=-std::max<int64_t>(1,wait);
                if (SetWaitableTimer(deadlineTimer.get(),&due,0,nullptr,nullptr,FALSE)) {
                    HANDLE waits[]={capture.sig->event.get(),deadlineTimer.get()};
                    WaitForMultipleObjects(2,waits,FALSE,20);
                    continue;
                }
            }
            WaitForSingleObject(capture.sig->event.get(),static_cast<DWORD>(std::max<int64_t>(1,wait/10000)));
            continue;
        }
        if (content && !screen.valid()) return 3;
        const int64_t begin=now100ns();
        int64_t stamp=begin;
        int64_t age=0;
        if (content) {
            auto size=pending.ContentSize();
            if (size.Width!=screen.width || size.Height!=screen.height) return 3;
            stamp=pending.SystemRelativeTime().count();
            // On an indirect display SystemRelativeTime can name the *next*
            // vblank. A future PTS cannot tell us how long we held a texture.
            if (stamp<=0 || stamp>begin || begin-stamp>50000000) stamp=fetched;
            age=(begin-fetched)/10;
            auto surface=pending.Surface().as<interop::IDirect3DDxgiInterfaceAccess>();
            com_ptr<ID3D11Texture2D> tex;
            check_hresult(surface->GetInterface(__uuidof(ID3D11Texture2D),tex.put_void()));
            scale.convert(tex.get());
            pending.Close();
            pending=nullptr;
        } else if (!userDesktop() || !screen.valid()) return 3;
        const bool key=!count || refresh || begin-lastIdr>=(content?30000000LL:100000000LL);
        const auto pts=std::max<int64_t>(lastPts+1,(stamp-start)*9/1000);
        auto packet=enc.encode(scale.latest(),uint64_t(pts),key);
        const auto encoded=now100ns();
        if (!count && !packet.key) throw std::runtime_error("missing initial IDR");
        if (packet.key) {lastIdr=begin;force=false;}
        lastPts=pts;
        ++count;
        // Pipe ABI: seven little-endian uint32 values followed by one complete
        // Annex-B access unit. No local UDP port, screenshots or frame files.
        const uint32_t head[7]={packet.length,uint32_t(pts),uint32_t((encoded-begin)/10),
            uint32_t(age),uint32_t(enc.currentRate),uint32_t(content)*2+uint32_t(packet.key),skipped};
        if (capture.sig->closed) return 3;
        writeAll(head,sizeof(head));
        writeAll(packet.data,packet.length);
        lastSent=begin;
        if (content) {
            deadline=std::max(deadline+interval,begin+(matched?interval/3:interval*3/4));
            lastContent=begin;
            tail=true;
        } else tail=false;
        refreshAt=lastSent+(count<3 ? 270000LL : tail ? std::max<int64_t>(310000,interval*2) : 9000000LL);
    }
}
int number(const wchar_t* text,int lo,int hi) {
    wchar_t* end{};
    auto n=wcstoll(text,&end,10);
    if (!*text || *end || n<lo || n>hi) throw std::runtime_error("invalid capture argument");
    return int(n);
}
}

int wmain(int argc, wchar_t** argv) {
    try {
        SetDefaultDllDirectories(LOAD_LIBRARY_SEARCH_SYSTEM32);
        SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
        winrt::init_apartment(winrt::apartment_type::multi_threaded);
        if (argc==2 && !wcscmp(argv[1],L"--self-test")) {synthetic();return 0;}
        if (argc==13 && !wcscmp(argv[1],L"--stream") &&
            GetFileType(GetStdHandle(STD_INPUT_HANDLE))==FILE_TYPE_PIPE &&
            GetFileType(GetStdHandle(STD_OUTPUT_HANDLE))==FILE_TYPE_PIPE) {
            wchar_t* end{};
            auto id=wcstoull(argv[2],&end,10);
            if (!id || *end) return 2;
            const Display screen{reinterpret_cast<HMONITOR>(id),
                number(argv[3],-65536,65536),number(argv[4],-65536,65536),
                number(argv[5],16,16384),number(argv[6],16,16384),number(argv[7],0,1)==1};
            return run(screen,number(argv[8],16,4096),number(argv[9],16,2160),
                number(argv[10],1,144),number(argv[11],2,100),number(argv[12],0,1)==1);
        }
        return 2;
    } catch (const winrt::hresult_error& err) {
        fprintf(stderr,"WinRT/D3D HRESULT %08lx\n",static_cast<unsigned long>(err.code().value));
    } catch (const std::exception& err) {
        fprintf(stderr,"%s\n",err.what());
    }
    return 1;
}
