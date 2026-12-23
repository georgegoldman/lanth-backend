package main

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type facetItem struct {
	Label string `json:"label" bson:"label"`
	Count int    `json:"count" bson:"count"`
}

type priceRange struct {
	Min *int64 `json:"min" bson:"min"`
	Max *int64 `json:"max" bson:"max"`
}

type storeFacet struct {
	Name         string  `json:"name" bson:"name"`
	City         string  `json:"city" bson:"city"`
	ProductCount int     `json:"product_count" bson:"product_count"`
	AvgRating    float64 `json:"avg_rating" bson:"avg_rating"`
	TotalSold    int     `json:"total_sold" bson:"total_sold"`
}

type otherFacets struct {
	FiveStarCount   int `json:"five_star_count" bson:"five_star_count"`
	HighRatedCount  int `json:"high_rated_count" bson:"high_rated_count"`
	InStockCount    int `json:"in_stock_count" bson:"in_stock_count"`
	DiscountedCount int `json:"discounted_count" bson:"discounted_count"`
}

type sortOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type searchFilters struct {
	Brands      []facetItem   `json:"brands" bson:"brands"`
	Merchants   []facetItem   `json:"merchants" bson:"merchants"`
	Cities      []facetItem   `json:"cities" bson:"cities"`
	Conditions  []facetItem   `json:"conditions" bson:"conditions"`
	ProductType []facetItem   `json:"product_types" bson:"product_types"`
	Sizes       []facetItem   `json:"sizes" bson:"sizes"`
	Colors      []facetItem   `json:"colors" bson:"colors"`
	PriceRange  []priceRange  `json:"price_range" bson:"price_range"`
	Stores      []storeFacet  `json:"stores" bson:"stores"`
	OtherRaw    []otherFacets `json:"-" bson:"other_raw"`
	Other       otherFacets   `json:"other" bson:"-"`
}

var dbSortOptions = []sortOption{
	{Value: "popular", Label: "Most Popular"},
	{Value: "reviews", Label: "Reviews"},
	{Value: "rating", Label: "Top Rated"},
	{Value: "newest", Label: "Newest"},
	{Value: "price_asc", Label: "Price: Low to High"},
	{Value: "price_desc", Label: "Price: High to Low"},
}

func facetGroup(field string) bson.A {
	return bson.A{
		bson.D{{Key: "$match", Value: bson.M{field: bson.M{"$exists": true, "$nin": bson.A{nil, ""}}}}},
		bson.D{
			{Key: "$group", Value: bson.D{
				{Key: "_id", Value: bson.M{"$toLower": "$" + field}},
				{Key: "label", Value: bson.M{"$first": "$" + field}},
				{Key: "count", Value: bson.M{"$sum": 1}},
			}},
		},
		bson.D{{Key: "$sort", Value: bson.D{{Key: "count", Value: -1}, {Key: "label", Value: 1}}}},
	}
}

func unwoundFacetGroup(field string, sortByLabel bool) bson.A {
	sortSpec := bson.D{{Key: "count", Value: -1}, {Key: "label", Value: 1}}
	if sortByLabel {
		sortSpec = bson.D{{Key: "label", Value: 1}}
	}
	return bson.A{
		bson.D{{Key: "$unwind", Value: "$" + field}},
		bson.D{{Key: "$match", Value: bson.M{field: bson.M{"$exists": true, "$nin": bson.A{nil, ""}}}}},
		bson.D{
			{Key: "$group", Value: bson.D{
				{Key: "_id", Value: bson.M{"$toLower": "$" + field}},
				{Key: "label", Value: bson.M{"$first": "$" + field}},
				{Key: "count", Value: bson.M{"$sum": 1}},
			}},
		},
		bson.D{{Key: "$sort", Value: sortSpec}},
	}
}

// queryValues parses both repeated (?color=Red&color=Black) and comma-separated (?color=Red,Black) params.
func queryValues(r *http.Request, key string) []string {
	raw := r.URL.Query()[key]
	if len(raw) == 0 {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			v := strings.TrimSpace(part)
			if v != "" && !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	return out
}

func exactInsensitivePatterns(values []string) []bson.Regex {
	regs := make([]bson.Regex, 0, len(values))
	for _, v := range values {
		regs = append(regs, bson.Regex{
			Pattern: "^" + regexp.QuoteMeta(v) + "$",
			Options: "i",
		})
	}
	return regs
}

func (a *App) searchProducts(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	collections := queryValues(r, "collection")
	brands := queryValues(r, "brand")
	merchants := queryValues(r, "merchant")
	cities := queryValues(r, "city")
	conditions := queryValues(r, "condition")
	productTypes := queryValues(r, "product_type")
	colors := queryValues(r, "color")
	sizes := queryValues(r, "size")
	sortBy := strings.TrimSpace(r.URL.Query().Get("sort"))
	if sortBy == "" {
		sortBy = "popular"
	}

	minPrice := int64(-1)
	if v := r.URL.Query().Get("min_price"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			minPrice = n
		}
	}
	maxPrice := int64(-1)
	if v := r.URL.Query().Get("max_price"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			maxPrice = n
		}
	}

	minRating := float64(-1)
	if v := r.URL.Query().Get("min_rating"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && f <= 5 {
			minRating = f
		}
	}
	inStock := strings.EqualFold(r.URL.Query().Get("in_stock"), "true") || r.URL.Query().Get("in_stock") == "1"
	hasDiscount := strings.EqualFold(r.URL.Query().Get("has_discount"), "true") || r.URL.Query().Get("has_discount") == "1"

	page := 1
	if v := r.URL.Query().Get("page"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			page = n
		}
	}
	limit := 24
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}

	// Base filter shared by the results and the facets.
	base := bson.M{"active": true}
	if len(collections) == 1 {
		base["collection_path"] = slugify(collections[0])
	} else if len(collections) > 1 {
		slugs := make([]string, 0, len(collections))
		for _, c := range collections {
			slugs = append(slugs, slugify(c))
		}
		base["collection_path"] = bson.M{"$in": slugs}
	}
	if q != "" {
		pattern := regexp.QuoteMeta(q)
		base["$or"] = []bson.M{
			{"name": bson.M{"$regex": pattern, "$options": "i"}},
			{"description": bson.M{"$regex": pattern, "$options": "i"}},
			{"brand": bson.M{"$regex": pattern, "$options": "i"}},
			{"merchant": bson.M{"$regex": pattern, "$options": "i"}},
			{"product_type": bson.M{"$regex": pattern, "$options": "i"}},
			{"store_city": bson.M{"$regex": pattern, "$options": "i"}},
		}
	}

	// Result filter = base + active facet selections + price/rating/stock constraints.
	resultFilter := bson.M{}
	for k, v := range base {
		resultFilter[k] = v
	}
	if len(brands) > 0 {
		resultFilter["brand"] = bson.M{"$in": exactInsensitivePatterns(brands)}
	}
	if len(merchants) > 0 {
		resultFilter["merchant"] = bson.M{"$in": exactInsensitivePatterns(merchants)}
	}
	if len(cities) > 0 {
		resultFilter["store_city"] = bson.M{"$in": exactInsensitivePatterns(cities)}
	}
	if len(conditions) > 0 {
		resultFilter["condition"] = bson.M{"$in": exactInsensitivePatterns(conditions)}
	}
	if len(productTypes) > 0 {
		resultFilter["product_type"] = bson.M{"$in": exactInsensitivePatterns(productTypes)}
	}
	if len(colors) > 0 {
		resultFilter["colors"] = bson.M{"$in": exactInsensitivePatterns(colors)}
	}
	if len(sizes) > 0 {
		resultFilter["sizes"] = bson.M{"$in": sizes}
	}
	if minPrice >= 0 {
		resultFilter["price"] = bson.M{"$gte": minPrice}
	}
	if maxPrice >= 0 {
		if cur, ok := resultFilter["price"].(bson.M); ok {
			cur["$lte"] = maxPrice
		} else {
			resultFilter["price"] = bson.M{"$lte": maxPrice}
		}
	}
	if minRating > 0 {
		resultFilter["rating"] = bson.M{"$gte": minRating}
	}
	if inStock {
		resultFilter["stock"] = bson.M{"$gt": 0}
	}
	if hasDiscount {
		resultFilter["discount_percent"] = bson.M{"$gt": 0}
	}

	sort := bson.D{{Key: "sold_count", Value: -1}, {Key: "review_count", Value: -1}, {Key: "rating", Value: -1}}
	switch sortBy {
	case "newest":
		sort = bson.D{{Key: "created_at", Value: -1}, {Key: "_id", Value: -1}}
	case "price_asc":
		sort = bson.D{{Key: "price", Value: 1}, {Key: "sold_count", Value: -1}}
	case "price_desc":
		sort = bson.D{{Key: "price", Value: -1}, {Key: "sold_count", Value: -1}}
	case "reviews":
		sort = bson.D{{Key: "review_count", Value: -1}, {Key: "rating", Value: -1}}
	case "rating":
		sort = bson.D{{Key: "rating", Value: -1}, {Key: "review_count", Value: -1}, {Key: "sold_count", Value: -1}}
	}

	total, err := a.products.CountDocuments(r.Context(), resultFilter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to count products")
		return
	}
	totalPages := int((total + int64(limit) - 1) / int64(limit))
	if totalPages < 1 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}

	cursor, err := a.products.Find(
		r.Context(),
		resultFilter,
		options.Find().SetSort(sort).SetSkip(int64((page-1)*limit)).SetLimit(int64(limit)),
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to search products")
		return
	}
	var products []Product
	if err := cursor.All(r.Context(), &products); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to decode products")
		return
	}
	if products == nil {
		products = []Product{}
	}

	// Facets computed directly in MongoDB for the current query/collection scope.
	facet := mongo.Pipeline{
		{{Key: "$match", Value: base}},
		{{Key: "$facet", Value: bson.D{
			{Key: "brands", Value: facetGroup("brand")},
			{Key: "merchants", Value: facetGroup("merchant")},
			{Key: "cities", Value: facetGroup("store_city")},
			{Key: "conditions", Value: facetGroup("condition")},
			{Key: "product_types", Value: facetGroup("product_type")},
			{Key: "sizes", Value: unwoundFacetGroup("sizes", true)},
			{Key: "colors", Value: unwoundFacetGroup("colors", false)},
			{Key: "price_range", Value: bson.A{
				bson.D{
					{Key: "$group", Value: bson.D{
						{Key: "_id", Value: nil},
						{Key: "min", Value: bson.M{"$min": "$price"}},
						{Key: "max", Value: bson.M{"$max": "$price"}},
					}},
				},
			}},
			{Key: "stores", Value: bson.A{
				bson.D{{Key: "$match", Value: bson.M{"merchant": bson.M{"$exists": true, "$nin": bson.A{nil, ""}}}}},
				bson.D{
					{Key: "$group", Value: bson.D{
						{Key: "_id", Value: bson.D{
							{Key: "name", Value: bson.M{"$toLower": "$merchant"}},
							{Key: "city", Value: bson.M{"$toLower": bson.M{"$ifNull": bson.A{"$store_city", ""}}}},
						}},
						{Key: "name", Value: bson.M{"$first": "$merchant"}},
						{Key: "city", Value: bson.M{"$first": bson.M{"$ifNull": bson.A{"$store_city", ""}}}},
						{Key: "product_count", Value: bson.M{"$sum": 1}},
						{Key: "avg_rating", Value: bson.M{"$avg": "$rating"}},
						{Key: "total_sold", Value: bson.M{"$sum": "$sold_count"}},
					}},
				},
				bson.D{{Key: "$sort", Value: bson.D{{Key: "product_count", Value: -1}, {Key: "total_sold", Value: -1}}}},
			}},
			{Key: "other_raw", Value: bson.A{
				bson.D{
					{Key: "$group", Value: bson.D{
						{Key: "_id", Value: nil},
						{Key: "five_star_count", Value: bson.M{"$sum": bson.M{"$cond": bson.A{bson.M{"$gte": bson.A{"$rating", 5}}, 1, 0}}}},
						{Key: "high_rated_count", Value: bson.M{"$sum": bson.M{"$cond": bson.A{bson.M{"$gte": bson.A{"$rating", 4.5}}, 1, 0}}}},
						{Key: "in_stock_count", Value: bson.M{"$sum": bson.M{"$cond": bson.A{bson.M{"$gt": bson.A{"$stock", 0}}, 1, 0}}}},
						{Key: "discounted_count", Value: bson.M{"$sum": bson.M{"$cond": bson.A{bson.M{"$gt": bson.A{"$discount_percent", 0}}, 1, 0}}}},
					}},
				},
			}},
		}}},
	}

	cur, err := a.products.Aggregate(r.Context(), facet)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build filters")
		return
	}
	var fr []searchFilters
	if err := cur.All(r.Context(), &fr); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to decode filters")
		return
	}
	filters := searchFilters{
		Brands:      []facetItem{},
		Merchants:   []facetItem{},
		Cities:      []facetItem{},
		Conditions:  []facetItem{},
		ProductType: []facetItem{},
		Sizes:       []facetItem{},
		Colors:      []facetItem{},
		PriceRange:  []priceRange{},
		Stores:      []storeFacet{},
	}
	if len(fr) > 0 {
		filters = fr[0]
		if len(filters.OtherRaw) > 0 {
			filters.Other = filters.OtherRaw[0]
		}
	}
	if filters.Brands == nil {
		filters.Brands = []facetItem{}
	}
	if filters.Merchants == nil {
		filters.Merchants = []facetItem{}
	}
	if filters.Cities == nil {
		filters.Cities = []facetItem{}
	}
	if filters.Conditions == nil {
		filters.Conditions = []facetItem{}
	}
	if filters.ProductType == nil {
		filters.ProductType = []facetItem{}
	}
	if filters.Sizes == nil {
		filters.Sizes = []facetItem{}
	}
	if filters.Colors == nil {
		filters.Colors = []facetItem{}
	}
	if filters.PriceRange == nil {
		filters.PriceRange = []priceRange{}
	}
	if filters.Stores == nil {
		filters.Stores = []storeFacet{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"products":      products,
		"total_results": total,
		"current_page":  page,
		"total_pages":   totalPages,
		"sort":          sortBy,
		"sort_options":  dbSortOptions,
		"filters":       filters,
	})
}
