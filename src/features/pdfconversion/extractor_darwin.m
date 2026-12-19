//go:build darwin && cgo

#import <Foundation/Foundation.h>
#import <Quartz/Quartz.h>
#import <Vision/Vision.h>
#import <CoreGraphics/CoreGraphics.h>

// The scale a page is rendered at before text recognition.
static const CGFloat DossierRenderScale = 2.0;
// The longest side, in pixels, of a rendered page.
static const CGFloat DossierMaximumSide = 4000.0;

static NSString *DossierRecognize(PDFPage *page) {
    NSRect bounds = [page boundsForBox:kPDFDisplayBoxMediaBox];
    if (bounds.size.width <= 0 || bounds.size.height <= 0) {
        return nil;
    }
    CGFloat scale = DossierRenderScale;
    CGFloat longest = MAX(bounds.size.width, bounds.size.height) * scale;
    if (longest > DossierMaximumSide) {
        scale = scale * DossierMaximumSide / longest;
    }
    size_t width = (size_t)ceil(bounds.size.width * scale);
    size_t height = (size_t)ceil(bounds.size.height * scale);
    CGColorSpaceRef colorSpace = CGColorSpaceCreateDeviceRGB();
    CGContextRef context = CGBitmapContextCreate(NULL, width, height, 8, 0, colorSpace,
                                                 (CGBitmapInfo)kCGImageAlphaPremultipliedLast);
    CGColorSpaceRelease(colorSpace);
    if (context == NULL) {
        return nil;
    }
    CGContextSetRGBFillColor(context, 1.0, 1.0, 1.0, 1.0);
    CGContextFillRect(context, CGRectMake(0, 0, width, height));
    CGContextScaleCTM(context, scale, scale);
    CGContextTranslateCTM(context, -bounds.origin.x, -bounds.origin.y);
    [page drawWithBox:kPDFDisplayBoxMediaBox toContext:context];
    CGImageRef image = CGBitmapContextCreateImage(context);
    CGContextRelease(context);
    if (image == NULL) {
        return nil;
    }

    VNRecognizeTextRequest *request = [[VNRecognizeTextRequest alloc] init];
    request.recognitionLevel = VNRequestTextRecognitionLevelAccurate;
    request.usesLanguageCorrection = YES;
    VNImageRequestHandler *handler = [[VNImageRequestHandler alloc] initWithCGImage:image options:@{}];
    NSError *error = nil;
    BOOL performed = [handler performRequests:@[request] error:&error];
    CGImageRelease(image);
    if (!performed || error != nil) {
        return nil;
    }
    NSMutableString *text = [NSMutableString string];
    for (VNRecognizedTextObservation *observation in request.results) {
        VNRecognizedText *candidate = [[observation topCandidates:1] firstObject];
        if (candidate != nil) {
            [text appendString:candidate.string];
            [text appendString:@"\n"];
        }
    }
    return text;
}

static char *DossierEncode(NSDictionary *result) {
    NSData *data = [NSJSONSerialization dataWithJSONObject:result options:0 error:nil];
    if (data == nil) {
        return NULL;
    }
    char *buffer = malloc(data.length + 1);
    if (buffer == NULL) {
        return NULL;
    }
    memcpy(buffer, data.bytes, data.length);
    buffer[data.length] = '\0';
    return buffer;
}

// Extracts the text of a PDF page by page. A page with too little text is
// rendered and recognised locally. The result is JSON; the caller frees it.
char *dossier_extract_pdf(const char *path, int minimumCharacters, int maximumPages) {
    @autoreleasepool {
        NSURL *location = [NSURL fileURLWithPath:[NSString stringWithUTF8String:path]];
        PDFDocument *document = [[PDFDocument alloc] initWithURL:location];
        if (document == nil) {
            return DossierEncode(@{@"error": @"damaged"});
        }
        if (document.isLocked && ![document unlockWithPassword:@""]) {
            return DossierEncode(@{@"error": @"encrypted"});
        }
        NSUInteger count = document.pageCount;
        if (count == 0) {
            return DossierEncode(@{@"error": @"damaged"});
        }
        if (count > (NSUInteger)maximumPages) {
            return DossierEncode(@{@"error": @"oversized"});
        }
        NSMutableArray *pages = [NSMutableArray arrayWithCapacity:count];
        NSCharacterSet *blank = [NSCharacterSet whitespaceAndNewlineCharacterSet];
        for (NSUInteger index = 0; index < count; index++) {
            @autoreleasepool {
                PDFPage *page = [document pageAtIndex:index];
                NSString *text = page.string ?: @"";
                BOOL recognised = NO;
                if ([text stringByTrimmingCharactersInSet:blank].length < (NSUInteger)minimumCharacters) {
                    NSString *recognisedText = page != nil ? DossierRecognize(page) : nil;
                    if ([recognisedText stringByTrimmingCharactersInSet:blank].length > 0) {
                        text = recognisedText;
                        recognised = YES;
                    }
                }
                BOOL failed = [text stringByTrimmingCharactersInSet:blank].length == 0;
                [pages addObject:@{@"text": text, @"ocr": @(recognised), @"failed": @(failed)}];
            }
        }
        return DossierEncode(@{@"error": @"", @"pages": pages});
    }
}
