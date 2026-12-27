// One process owns exactly one temporary display. There is no "remove by ID"
// operation: releasing this process can never unplug another app's display.
// CGVirtualDisplay is not public API. Detect it at runtime and isolate it from
// the recorder so an OS change cannot break capture of existing displays.
#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <unistd.h>

@interface OUDescriptor : NSObject
@property (nonatomic, copy) NSString *name;
@property (nonatomic, strong) id queue;
@property (nonatomic) unsigned int vendorID, productID, serialNum, serialNumber;
@property (nonatomic) unsigned int maxPixelsWide, maxPixelsHigh;
@property (nonatomic) CGSize sizeInMillimeters;
@property (nonatomic) CGPoint redPrimary, greenPrimary, bluePrimary, whitePoint;
@end
@interface OUMode : NSObject
- (instancetype)initWithWidth:(unsigned int)width height:(unsigned int)height refreshRate:(double)rate;
@end
@interface OUSettings : NSObject
@property (nonatomic) unsigned int hiDPI;
@property (nonatomic, strong) NSArray *modes;
@end
@interface OUDisplay : NSObject
- (instancetype)initWithDescriptor:(id)descriptor;
- (BOOL)applySettings:(id)settings;
@property (nonatomic, readonly) CGDirectDisplayID displayID;
@end

static Class descriptorType, modeType, settingsType, displayType;
static OUDisplay *owned, *anchor;
static dispatch_source_t input;

static BOOL supports(Class type, NSArray<NSString *> *names) {
    if (!type) return NO;
    for (NSString *name in names)
        if (![type instancesRespondToSelector:NSSelectorFromString(name)]) return NO;
    return YES;
}

static BOOL available(void) {
    descriptorType = NSClassFromString(@"CGVirtualDisplayDescriptor");
    modeType = NSClassFromString(@"CGVirtualDisplayMode");
    settingsType = NSClassFromString(@"CGVirtualDisplaySettings");
    displayType = NSClassFromString(@"CGVirtualDisplay");
    return supports(descriptorType, @[@"setName:", @"setQueue:", @"setVendorID:", @"setProductID:",
                                      @"setSerialNum:", @"setMaxPixelsWide:", @"setMaxPixelsHigh:",
                                      @"setSizeInMillimeters:", @"setRedPrimary:", @"setGreenPrimary:",
                                      @"setBluePrimary:", @"setWhitePoint:"]) &&
           supports(modeType, @[@"initWithWidth:height:refreshRate:"]) &&
           supports(settingsType, @[@"setHiDPI:", @"setModes:"]) &&
           supports(displayType, @[@"initWithDescriptor:", @"displayID", @"applySettings:"]);
}

static BOOL onlyMain(CGDirectDisplayID main) {
    CGDirectDisplayID ids[2];
    uint32_t count = 0;
    return main && CGGetOnlineDisplayList(2, ids, &count) == kCGErrorSuccess &&
           count == 1 && ids[0] == main && CGDisplayIsActive(main) && !CGDisplayIsInMirrorSet(main);
}

static OUDisplay *create(BOOL primary) {
    unsigned int width = primary ? 1920 : 2360, height = primary ? 1080 : 1640;
    unsigned int scale = primary ? 1 : 2;
    OUDescriptor *d = [descriptorType new];
    d.name = primary ? @"Olanvia UU · Main" : @"Olanvia UU";
    d.queue = dispatch_get_main_queue();
    d.vendorID = 0x4F55;
    d.productID = primary ? 8 : 11;
    unsigned int serial = primary ? 1080 : 1101;
    d.serialNum = serial;
    if ([d respondsToSelector:@selector(setSerialNumber:)]) d.serialNumber = serial;
    d.maxPixelsWide = width;
    d.maxPixelsHigh = height;
    // A high-density physical size on the 1x primary can cause macOS to
    // start it at half resolution, displacing windows on a headless Mac.
    d.sizeInMillimeters = primary ? CGSizeMake(508, 286) : CGSizeMake(227, 158);
    d.whitePoint = CGPointMake(0.3127, 0.3290);
    d.redPrimary = CGPointMake(0.640, 0.330);
    d.greenPrimary = CGPointMake(0.300, 0.600);
    d.bluePrimary = CGPointMake(0.150, 0.060);
    OUMode *mode = [(OUMode *)[modeType alloc] initWithWidth:width / scale height:height / scale refreshRate:60.0];
    if (!mode) return nil;
    OUSettings *settings = [settingsType new];
    settings.hiDPI = scale - 1;
    settings.modes = @[mode];
    OUDisplay *display = [(OUDisplay *)[displayType alloc] initWithDescriptor:d];
    return [display applySettings:settings] ? display : nil;
}

static void tick(void) {
    [NSRunLoop.mainRunLoop runUntilDate:[NSDate dateWithTimeIntervalSinceNow:0.05]];
}

static BOOL waitForPrimary(CGRect before) {
    int stable = 0;
    double until = NSProcessInfo.processInfo.systemUptime + 1.8;
    while (NSProcessInfo.processInfo.systemUptime < until) {
        tick();
        CGDirectDisplayID main = anchor.displayID;
        if (CGMainDisplayID() != main || !onlyMain(main) ||
            !CGRectEqualToRect(CGDisplayBounds(main), before)) stable = 0;
        else if (++stable >= 3) return YES;
    }
    return NO;
}

// Never persist layout settings or move another display. Refuse mirrors,
// transient modes, concurrent hot-plugs and a changed primary.
static BOOL waitForDesktop(CGDirectDisplayID main, CGRect before) {
    CGDirectDisplayID screen = owned.displayID;
    if (!screen || screen == main) return NO;
    CGPoint right = CGPointMake(CGRectGetMaxX(before), CGRectGetMinY(before));
    BOOL positioned = NO;
    int stable = 0;
    double until = NSProcessInfo.processInfo.systemUptime + 3.0;
    while (NSProcessInfo.processInfo.systemUptime < until) {
        tick();
        uint32_t count = 0;
        if (CGGetOnlineDisplayList(0, NULL, &count) != kCGErrorSuccess || count > 2) return NO;
        CGRect bounds = CGDisplayBounds(screen);
        if (count != 2 || CGMainDisplayID() != main || !CGDisplayIsActive(screen) ||
            !CGDisplayIsActive(main) || CGDisplayIsInMirrorSet(main) || CGDisplayIsInMirrorSet(screen) ||
            !CGRectEqualToRect(CGDisplayBounds(main), before) ||
            bounds.size.width != 1180 || bounds.size.height != 820) {
            stable = 0;
            continue;
        }
        if (!CGPointEqualToPoint(bounds.origin, right)) {
            stable = 0;
            if (positioned) continue;
            CGDisplayConfigRef config = NULL;
            if (CGBeginDisplayConfiguration(&config) != kCGErrorSuccess) return NO;
            if (CGConfigureDisplayOrigin(config, screen, (int32_t)right.x, (int32_t)right.y) != kCGErrorSuccess) {
                CGCancelDisplayConfiguration(config);
                return NO;
            }
            if (CGCompleteDisplayConfiguration(config, kCGConfigureForSession) != kCGErrorSuccess) return NO;
            positioned = YES;
            continue;
        }
        if (++stable >= 3) return YES;
    }
    return NO;
}

static int run(const char *expected, BOOL headless) {
    CGDirectDisplayID main = CGMainDisplayID();
    if (!onlyMain(main) || main != strtoul(expected, NULL, 10)) return 3;
    CGRect before = CGDisplayBounds(main);
    if (CGRectIsEmpty(before)) return 3;
    // macOS removes the built-in 'unkn'/'virt' fallback as soon as a real
    // or virtual display appears. Supply an equivalent 1x primary first.
    BOOL fallback = CGDisplayModelNumber(main) == 0x76697274 && CGDisplayVendorNumber(main) == 0x756e6b6e;
    if (headless != fallback) return 3;
    if (fallback) {
        if (before.size.width != 1920 || before.size.height != 1080) return 3;
        anchor = create(YES);
        if (!anchor || !waitForPrimary(before)) return 4;
        main = anchor.displayID;
    }
    owned = create(NO);
    if (!owned || !waitForDesktop(main, before)) return 5;

    // The private pipe also closes on crash, shutdown or app replacement.
    input = dispatch_source_create(DISPATCH_SOURCE_TYPE_READ, STDIN_FILENO, 0, dispatch_get_main_queue());
    if (!input) return 6;
    dispatch_source_set_event_handler(input, ^{
        owned = nil;
        anchor = nil;
        exit(0);
    });
    dispatch_resume(input);
    // A fresh, independent --probe checks native pixel modes in the host.
    // CoreGraphics may cache an old mode list inside the creating process.
    printf("{\"ID\":\"%u\",\"Primary\":\"%u\"}\n", owned.displayID, main);
    fflush(stdout);
    dispatch_main();
}

int main(int argc, const char *argv[]) {
    @autoreleasepool {
        @try {
            if (!available()) return 2;
            if (argc == 2 && !strcmp(argv[1], "--check")) return 0;
            if (argc != 4 || strcmp(argv[1], "--create") ||
                (strcmp(argv[3], "physical") && strcmp(argv[3], "fallback"))) return 2;
            int status = run(argv[2], !strcmp(argv[3], "fallback"));
            owned = nil;
            anchor = nil;
            return status;
        } @catch (NSException *exception) {
            return 7;
        }
    }
}
