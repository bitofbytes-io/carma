package repository_test

import "time"

// testToday is the household date repository tests read through when the date
// boundary is not what they test. It falls after every record they save.
var testToday = time.Date(2027, time.December, 31, 0, 0, 0, 0, time.UTC)
