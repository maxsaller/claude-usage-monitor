package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation
#import <Foundation/Foundation.h>

static bool uses12HourClock(void) {
	@autoreleasepool {
		NSString *format = [NSDateFormatter dateFormatFromTemplate:@"j" options:0 locale:[NSLocale currentLocale]];
		return [format containsString:@"a"];
	}
}
*/
import "C"

const (
	clock12 = "3:04 PM"
	clock24 = "15:04"
)

// systemClock is the time layout that matches the 12 or 24-hour setting in
// System Settings.
func systemClock() string {
	if C.uses12HourClock() {
		return clock12
	}
	return clock24
}
