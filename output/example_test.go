package output_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/output"
)

func ExampleSlugify() {
	fmt.Println(output.Slugify("https://www.manyvids.com/Profile/1000001/jane-eyre/Store/Videos"))
	// Output: www-manyvids-com-profile-1000001-jane-eyre-store-videos-0e51b52b
}

func ExampleEscapeCSVFormula() {
	fmt.Println(output.EscapeCSVFormula("=HYPERLINK(\"http://evil\")"))
	fmt.Println(output.EscapeCSVFormula("plain title"))
	// Output:
	// '=HYPERLINK("http://evil")
	// plain title
}

// WriteCSV takes a path; a scraped title that a spreadsheet would read as a
// formula is written with a leading quote.
func ExampleWriteCSV() {
	dir, err := os.MkdirTemp("", "fss-example-")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()

	path := filepath.Join(dir, "studio.csv")
	err = output.WriteCSV([]models.Scene{
		{ID: "1", SiteID: "example", Title: "=1+1", URL: "https://example.com/1"},
	}, path)
	if err != nil {
		fmt.Println(err)
		return
	}
	data, _ := os.ReadFile(path)
	fmt.Println(strings.Contains(string(data), "'=1+1"))
	// Output: true
}
