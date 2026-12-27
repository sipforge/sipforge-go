package message

import "strings"

func trimCompositionSpace(value string) string {
	return strings.Trim(value, " \t\r\n")
}

func validCompositionRefresh(value string) bool {
	value = strings.TrimPrefix(value, "+")
	var positive bool
	for i := range len(value) {
		digit := value[i]
		if digit < '0' || digit > '9' {
			return false
		}
		positive = positive || digit != '0'
	}
	return positive
}

func validCompositionDateTime(value string) bool {
	date, clock, found := strings.Cut(value, "T")
	return found && validCompositionDate(date) && validCompositionClock(clock)
}

func validCompositionDate(date string) bool {
	year, monthDay, found := strings.Cut(strings.TrimPrefix(date, "-"), "-")
	if !found || len(year) < 4 || len(year) > 4 && year[0] == '0' || len(monthDay) != 5 || monthDay[2] != '-' {
		return false
	}
	// A Gregorian leap year depends only on the year modulo 400.
	var nonzero bool
	var cycle int
	for i := range len(year) {
		digit := year[i]
		if digit < '0' || digit > '9' {
			return false
		}
		nonzero = nonzero || digit != '0'
		cycle = (cycle*10 + int(digit-'0')) % 400
	}
	month := compositionTwoDigits(monthDay[:2])
	day := compositionTwoDigits(monthDay[3:])
	if !nonzero || month < 1 || month > 12 || day < 1 {
		return false
	}
	days := [...]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
	maxDay := days[month-1]
	if month == 2 && cycle%4 == 0 && (cycle%100 != 0 || cycle == 0) {
		maxDay++
	}
	return day <= maxDay
}

func validCompositionClock(clock string) bool {
	if len(clock) < 8 || clock[2] != ':' || clock[5] != ':' {
		return false
	}
	hour := compositionTwoDigits(clock[:2])
	minute := compositionTwoDigits(clock[3:5])
	second := compositionTwoDigits(clock[6:8])
	if hour < 0 || hour > 24 || minute < 0 || minute > 59 || second < 0 || second > 60 {
		return false
	}
	zero := minute == 0 && second == 0
	tail := clock[8:]
	if fraction, found := strings.CutPrefix(tail, "."); found {
		end := 0
		for end < len(fraction) && fraction[end] >= '0' && fraction[end] <= '9' {
			zero = zero && fraction[end] == '0'
			end++
		}
		if end == 0 {
			return false
		}
		tail = fraction[end:]
	}
	return (hour < 24 || zero) && validCompositionZone(tail)
}

func validCompositionZone(zone string) bool {
	if zone == "" || zone == "Z" {
		return true
	}
	if len(zone) != 6 || (zone[0] != '+' && zone[0] != '-') || zone[3] != ':' {
		return false
	}
	hour := compositionTwoDigits(zone[1:3])
	minute := compositionTwoDigits(zone[4:])
	return hour >= 0 && minute >= 0 && minute < 60 && (hour < 14 || hour == 14 && minute == 0)
}

// compositionTwoDigits reads a field already delimited to two bytes.
func compositionTwoDigits(s string) int {
	if s[0] < '0' || s[0] > '9' || s[1] < '0' || s[1] > '9' {
		return -1
	}
	return 10*int(s[0]-'0') + int(s[1]-'0')
}
