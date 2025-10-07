package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const baseURL = "https://nominatim.openstreetmap.org/search"

// Struct to unmarshal JSON response
type GeocodeResult struct {
	DisplayName string    `json:"display_name"`
	Lat         float64   `json:"lat,string"`
	Lon         float64   `json:"lon,string"`
	Class       string    `json:"class"`
	Type        string    `json:"type"`
	Addresstype string    `json:"addresstype"`
	PlaceId     int64     `json:"place_id"`
	ExtraTags   ExtraTags `json:"extratags"`
	Address     Address   `json:"address"`
}

type Station struct {
	Name                   string  `json:"name"`
	City                   string  `json:"city"`
	StationLat             float64 `json:"station_lat"`
	StationLon             float64 `json:"station_lon"`
	CityLat                float64 `json:"city_lat"`
	CityLon                float64 `json:"city_lon"`
	DistanceFromCityCenter float64 `json:"distance_from_city_center"`
}

type Address struct {
	City   string `json:"city"`
	State  string `json:"state"`
	Region string `json:"region"`
}

type ExtraTags struct {
	Subway          string `json:"subway"`
	Train           string `json:"train"`
	Operator        string `json:"operator"`
	RailwayRef      string `json:"railway:ref"`
	PublicTransport string `json:"public_transport"`
}

var directions = []string{"东", "西", "南", "北"}

func main() {
	file, err := os.Open("result.jsonl")
	if err != nil {
		log.Fatalf("Failed to open file: %v", err)
	}
	defer file.Close()

	cityPopulations := readCityPopulations()

	var distances []float64
	scanner := bufio.NewScanner(file)

	closests := make(map[string]float64)

	for scanner.Scan() {
		line := scanner.Text()
		var station Station
		if err := json.Unmarshal([]byte(line), &station); err != nil {
			log.Printf("Skipping invalid line: %v", err)
			continue
		}

		if _, found := cityPopulations[station.City]; !found {
			continue
		}

		if _, found := closests[station.City]; !found {
			closests[station.City] = math.MaxFloat64
		}
		closests[station.City] = math.Min(closests[station.City], station.DistanceFromCityCenter)

		if station.DistanceFromCityCenter <= 100 {
			distances = append(distances, station.DistanceFromCityCenter)
		} else {
			fmt.Println("Skipping unrealistic distance for station:", station.Name, "Distance:", station.DistanceFromCityCenter)
		}
	}

	if err := scanner.Err(); err != nil {
		log.Fatalf("Scanner error: %v", err)
	}

	if len(distances) == 0 {
		fmt.Println("No valid distances under 100 found.")
		return
	}

	calcStats(distances)

	closetsDistances := make([]float64, 0, len(closests))
	for _, dist := range closests {
		closetsDistances = append(closetsDistances, dist)
	}
	fmt.Println("Statistics for closest distances:")
	calcStats(closetsDistances)

	//ParseAndFetchData()
}

func calcStats(distances []float64) {
	// Sort and compute statistics
	sort.Float64s(distances)
	n := len(distances)

	// Average
	sum := 0.0
	for _, d := range distances {
		sum += d
	}
	average := sum / float64(n)

	median := percentile(distances, 50)
	p25 := percentile(distances, 25)
	p75 := percentile(distances, 75)

	// Output
	fmt.Printf("Count: %d\n", n)
	fmt.Printf("Average: %.4f km\n", average)
	fmt.Printf("P25: %.4f km\n", p25)
	fmt.Printf("Median (P50): %.4f km\n", median)
	fmt.Printf("P75: %.4f km\n", p75)

}

// Nearest-rank percentile (p between 0 and 100)
func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if p <= 0 {
		return sorted[0]
	}
	if p >= 100 {
		return sorted[len(sorted)-1]
	}
	rank := int(math.Ceil((p / 100.0) * float64(len(sorted))))
	index := rank - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

func ParseAndFetchData() {
	cachedCity := make(map[string]*GeocodeResult)
	// Compile the regex to find any Chinese characters ending with 市
	cityRegex := regexp.MustCompile(`[\p{Han}]+市`)

	// Open the JSON file
	file, err := os.Open("stations.json")
	if err != nil {
		log.Fatalf("Failed to open file: %v", err)
	}
	defer file.Close()

	// Read file contents
	bytes, err := io.ReadAll(file)
	if err != nil {
		log.Fatalf("Failed to read file: %v", err)
	}

	// Parse JSON into slice of Station
	var stations []Station
	if err := json.Unmarshal(bytes, &stations); err != nil {
		log.Fatalf("Failed to unmarshal JSON: %v", err)
	}

	resultFile, err := os.Create("result.jsonl")
	if err != nil {
		fmt.Println("Error creating file:", err)
		return
	}
	defer resultFile.Close()

	for _, station := range stations {
		// if station.Name != "西九龙" {
		// 	continue
		// }
		fmt.Println("Station:", station.Name)

		trainGeoCode := fetchGeocodeForTrainStation(station.Name)
		station.StationLat = trainGeoCode.Lat
		station.StationLon = trainGeoCode.Lon

		city := trainGeoCode.Address.State
		if !strings.HasSuffix(city, "市") {
			city = trainGeoCode.Address.City
		}
		if !strings.HasSuffix(city, "市") {
			city = trainGeoCode.Address.Region
		}
		if !strings.HasSuffix(city, "市") {
			// Find the first match
			match := cityRegex.FindString(trainGeoCode.DisplayName)
			if match != "" {
				city = match
			}
		}
		if !strings.HasSuffix(city, "市") {
			city = removeDirectionSuffix(station.Name) + "市"
		}
		// some are set manually in the data file
		if station.City != "" {
			city = station.City
		}

		station.City = city
		if _, found := cachedCity[city]; !found {
			cityCenterGeoCode := fetchGeocodeForCity(city)
			if cityCenterGeoCode == nil {
				fmt.Println("Failed to fetch city center for", city)
				continue
			}
			cachedCity[city] = cityCenterGeoCode
		}
		cityCenterGeoCode := cachedCity[city]
		station.CityLat = cityCenterGeoCode.Lat
		station.CityLon = cityCenterGeoCode.Lon

		distance := haversine(trainGeoCode.Lat, trainGeoCode.Lon, cityCenterGeoCode.Lat, cityCenterGeoCode.Lon)
		station.DistanceFromCityCenter = distance
		fmt.Println("Distance from station", station.Name, "to city center", station.City, "is", distance, "km")

		data, err := json.Marshal(station)
		if err != nil {
			fmt.Println("Error marshaling JSON:", err)
			continue
		}

		_, err = resultFile.Write(append(data, '\n')) // Write one JSON object per line
		if err != nil {
			fmt.Println("Error writing to file:", err)
			return
		}
	}
}

// Generic fetch function with a filtering predicate
func fetchGeocode(location string, exclusion []string, predicate func(GeocodeResult) bool) (*GeocodeResult, []GeocodeResult) {
	params := url.Values{}
	params.Add("q", location)
	params.Add("format", "json")
	params.Add("addressdetails", "1")
	params.Add("extratags", "1")
	params.Add("limit", "10")
	params.Add("countrycodes", "cn") // Restrict to China
	if len(exclusion) > 0 {
		params.Add("exclude_place_ids", strings.Join(exclusion, ","))
	}

	fullURL := fmt.Sprintf("%s?%s", baseURL, params.Encode())

	req, err := http.NewRequest("GET", fullURL, nil)
	if err != nil {
		panic(err)
	}
	req.Header.Set("User-Agent", "train-city-center-app")

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		panic(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		panic(err)
	}

	var results []GeocodeResult
	if err := json.Unmarshal(body, &results); err != nil {
		panic(err)
	}

	time.Sleep(1 * time.Second) // Respectful delay to avoid rate limiting

	//fmt.Println(string(body))
	for _, result := range results {
		//fmt.Println("Fetched:", result.DisplayName, "Type:", result.Type, "Class:", result.Class, "AddressType:", result.Addresstype, "PlaceId:", result.PlaceId)
		if predicate(result) {
			fmt.Printf("- %s (Lat: %f, Lon: %f)\n", result.DisplayName, result.Lat, result.Lon)
			return &result, results
		}
	}

	fmt.Println("No matching result found for", location)
	return nil, results
}

// Fetch train station
func fetchGeocodeForTrainStation(stationName string) *GeocodeResult {
	return fetchGeocodeRecursive(stationName+" railway station", nil, 0, func(r GeocodeResult) bool {
		return r.Type == "station" && r.Class == "railway" && r.ExtraTags.Subway != "yes"
	})
}

// Fetch city
func fetchGeocodeForCity(location string) *GeocodeResult {
	return fetchGeocodeRecursive(location, nil, 0, func(r GeocodeResult) bool {
		return r.Addresstype == "city" || (r.Addresstype == "suburb" && strings.Contains(r.DisplayName, "香港"))
	})
}

// Generic fetch function with a filtering predicate
func fetchGeocodeRecursive(location string, exclude []string, attempt int, predicate func(GeocodeResult) bool) *GeocodeResult {
	if attempt >= 10 {
		return nil
	}

	result, results := fetchGeocode(location, exclude, func(r GeocodeResult) bool {
		return predicate(r)
	})

	if result != nil {
		return result
	}

	// Build list of Place IDs to exclude
	newExclude := make([]string, 0, len(results))
	for _, r := range results {
		newExclude = append(newExclude, fmt.Sprintf("%d", r.PlaceId))
	}

	// Add to existing exclude list
	combinedExclude := append(exclude, newExclude...)

	// Recurse with incremented attempt
	return fetchGeocodeRecursive(location, combinedExclude, attempt+1, predicate)
}

// haversine calculates the distance between two points given lat/long in kilometers
func haversine(lat1, lon1, lat2, lon2 float64) float64 {
	const earthRadius = 6371 // Earth radius in kilometers

	// Convert degrees to radians
	lat1Rad := lat1 * math.Pi / 180
	lon1Rad := lon1 * math.Pi / 180
	lat2Rad := lat2 * math.Pi / 180
	lon2Rad := lon2 * math.Pi / 180

	// Haversine formula
	dLat := lat2Rad - lat1Rad
	dLon := lon2Rad - lon1Rad

	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1Rad)*math.Cos(lat2Rad)*math.Sin(dLon/2)*math.Sin(dLon/2)

	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))

	return earthRadius * c
}

func removeDirectionSuffix(name string) string {
	if name == "" || utf8.RuneCountInString(name) < 2 {
		return name
	}

	// Get the last rune
	runes := []rune(name)
	lastChar := string(runes[len(runes)-1])

	for _, dir := range directions {
		if lastChar == dir {
			return string(runes[:len(runes)-1])
		}
	}
	return name
}

func readCityPopulations() map[string]int {

	// Read the entire contents of the JSON file.
	// os.ReadFile returns the file's contents as a byte slice.
	fileBytes, err := os.ReadFile("large_cities.json")
	if err != nil {
		log.Fatalf("Error reading file: %v", err)
	}

	// Declare a map to hold the city population data.
	var cityPopulations map[string]int

	// Unmarshal the JSON data from the file into the map.
	err = json.Unmarshal(fileBytes, &cityPopulations)
	if err != nil {
		log.Fatalf("Error unmarshalling JSON: %v", err)
	}
	return cityPopulations
}
