package publiccode

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"

	urlutil "github.com/publiccodeyml/libpubliccode/v5/internal"
)

// RFC 3986 scheme = ALPHA *( ALPHA / DIGIT / "+" / "-" / "." ).
var urlSchemeRegexp = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*):`)

// hasFieldError reports whether structural validation already rejected key.
func hasFieldError(results ValidationResults, key string) bool {
	for _, result := range results {
		if err, ok := errors.AsType[ValidationError](result); ok {
			// Map keys such as en-GB remain in brackets in structural errors.
			field := strings.ReplaceAll(strings.ReplaceAll(err.Key, "[", "."), "]", "")
			if field != key {
				continue
			}

			return true
		}
	}

	return false
}

type validateFn func(
	ctx context.Context, publiccode PublicCode, parser *Parser, results ValidationResults, network bool,
	baseURL *url.URL,
) error

// validateFieldsV0 validates publiccode.yml with additional rules not validatable
// with go-playground/validator
// It returns any error encountered as ValidationResults.
func validateFieldsV0( //nolint:maintidx
	ctx context.Context, publiccode PublicCode, parser *Parser, results ValidationResults, network bool, baseURL *url.URL,
) error {
	publiccodev0, ok := publiccode.(*PublicCodeV0)
	if !ok {
		return fmt.Errorf("internal: expected *PublicCodeV0, got %T", publiccode) //nolint:err113 // dynamic type name
	}

	parser = parser.withURLChecks()

	var vr ValidationResults

	checksNetwork := network && !parser.disableExternalChecks

	if checksNetwork && publiccodev0.URL != nil && !hasFieldError(results, "url") {
		if reachable, err := parser.isReachable(ctx, *(*url.URL)(publiccodev0.URL)); !reachable {
			vr = append(vr, newUnreachableError("url", publiccodev0.URL, err))
		}

		if !parser.isRepo(ctx, (*url.URL)(publiccodev0.URL)) {
			vr = append(vr, newValidationError("url", "is not a valid code repository"))
		}
	}

	if checksNetwork && publiccodev0.LandingURL != nil && !hasFieldError(results, "landingURL") {
		if reachable, err := parser.isReachable(ctx, *(*url.URL)(publiccodev0.LandingURL)); !reachable {
			vr = append(vr, newUnreachableError("landingURL", publiccodev0.LandingURL, err))
		}
	}

	if checksNetwork && publiccodev0.Roadmap != nil && !hasFieldError(results, "roadmap") {
		if reachable, err := parser.isReachable(ctx, *(*url.URL)(publiccodev0.Roadmap)); !reachable {
			vr = append(vr, newUnreachableError("roadmap", publiccodev0.Roadmap, err))
		}
	}

	if publiccodev0.Logo != nil && *publiccodev0.Logo != "" {
		if err := isRepositoryPathOrURL(*publiccodev0.Logo, "logo"); err != nil {
			vr = append(vr, err)
		} else if !parser.disableExternalChecks {
			u := parser.resolveFile(ctx, "logo", *publiccodev0.Logo, baseURL, network, &vr)
			if u != nil {
				validLogo, err := parser.validLogo(ctx, *u, network)
				if !validLogo {
					vr = append(vr, newValidationError("logo", err.Error()).withCause(err))
				}
			}
		}
	}

	if publiccodev0.MonochromeLogo != nil && *publiccodev0.MonochromeLogo != "" {
		vr = append(vr, newValidationWarning(
			"monochromeLogo",
			"This key is DEPRECATED and will be removed in the future. Use 'logo' instead",
		))

		if err := isRepositoryPathOrURL(*publiccodev0.MonochromeLogo, "monochromeLogo"); err != nil {
			vr = append(vr, err)
		} else if !parser.disableExternalChecks {
			u := parser.resolveFile(ctx, "monochromeLogo", *publiccodev0.MonochromeLogo, baseURL, network, &vr)
			if u != nil {
				validLogo, err := parser.validLogo(ctx, *u, network)
				if !validLogo {
					vr = append(vr, newValidationError("monochromeLogo", err.Error()).withCause(err))
				}
			}
		}
	}

	if publiccodev0.IntendedAudience != nil {
		// This is not ideal, but we need to revalidate the countries
		// here, because otherwise we could get a warning and the advice
		// to use uppercase on an invalid country.
		if publiccodev0.IntendedAudience.Countries != nil {
			for i, c := range *publiccodev0.IntendedAudience.Countries {
				if sharedValidate.Var(c, "iso3166_1_alpha2_lower_or_upper") == nil && c == strings.ToLower(c) {
					vr = append(vr, newValidationWarningf(
						fmt.Sprintf("intendedAudience.countries[%d]", i),
						"Lowercase country codes are DEPRECATED. Use uppercase instead ('%s')", strings.ToUpper(c),
					))
				}
			}
		}

		if publiccodev0.IntendedAudience.Scope != nil {
			for i, scope := range *publiccodev0.IntendedAudience.Scope {
				if scope == "government" {
					vr = append(vr, newValidationWarning(
						fmt.Sprintf("intendedAudience.scope[%d]", i),
						"The 'government' scope is DEPRECATED and will be removed in the future. It's safe to drop it",
					))
				}
			}
		}

		if publiccodev0.IntendedAudience.UnsupportedCountries != nil {
			vr = append(vr, newValidationWarning(
				"intendedAudience.unsupportedCountries",
				"This key is DEPRECATED and will be removed in the future. "+
					"Use 'intendedAudience.countries' to list the targeted countries instead",
			))

			for i, c := range *publiccodev0.IntendedAudience.UnsupportedCountries {
				if sharedValidate.Var(c, "iso3166_1_alpha2_lower_or_upper") == nil && c == strings.ToLower(c) {
					vr = append(vr, newValidationWarningf(
						fmt.Sprintf("intendedAudience.unsupportedCountries[%d]", i),
						"Lowercase country codes are DEPRECATED. Use uppercase instead ('%s')", strings.ToUpper(c),
					))
				}
			}
		}
	}

	if publiccodev0.Maintenance.Contacts != nil {
		for i, contact := range *publiccodev0.Maintenance.Contacts {
			if contact.Phone == nil || *contact.Phone == "" {
				continue
			}

			if sharedValidate.Var(*contact.Phone, "e164") != nil {
				vr = append(vr, newValidationWarning(
					fmt.Sprintf("maintenance.contacts[%d].phone", i),
					"Phone numbers SHOULD use the E.164 format, e.g. '+3923113215112'",
				))
			}
		}
	}

	if publiccodev0.Legal.AuthorsFile != nil {
		vr = append(vr, newValidationWarning(
			"legal.authorsFile",
			"This key is DEPRECATED and will be removed in the future. It's safe to drop it",
		))

		if err := isRepositoryPathOrURL(*publiccodev0.Legal.AuthorsFile, "legal.authorsFile"); err != nil {
			vr = append(vr, err)
		} else if !parser.disableExternalChecks {
			u := parser.resolveFile(ctx, "legal.authorsFile", *publiccodev0.Legal.AuthorsFile, baseURL, network, &vr)
			if u != nil {
				exists, err := parser.fileExists(ctx, *u, network)
				if !exists {
					vr = append(vr, newValidationErrorf(
						"legal.authorsFile", "'%s' does not exist: %s", urlutil.DisplayURL(u), err.Error(),
					).withCause(err))
				}
			}
		}
	}

	if publiccodev0.Legal.RepoOwner != nil {
		vr = append(vr, newValidationWarning(
			"legal.repoOwner",
			"This key is DEPRECATED and will be removed in the future. Use 'organisation.name' instead",
		))
	}

	if publiccodev0.InputTypes != nil {
		vr = append(vr, newValidationWarning(
			"inputTypes",
			"This key is DEPRECATED and will be removed in the future. It's safe to drop it",
		))
	}

	if publiccodev0.DependsOn != nil && publiccodev0.DependsOn.Open != nil {
		vr = append(vr, newValidationWarning(
			"dependsOn.open",
			"This key is DEPRECATED and will be removed in the future. It's safe to drop it",
		))
	}

	if publiccodev0.UsedBy != nil {
		vr = append(vr, newValidationWarning(
			"usedBy",
			"This key is DEPRECATED and will be removed in the future. It's safe to drop it",
		))
	}

	if publiccodev0.OutputTypes != nil {
		vr = append(vr, newValidationWarning(
			"outputTypes",
			"This key is DEPRECATED and will be removed in the future. It's safe to drop it",
		))
	}

	for lang, desc := range publiccodev0.Description {
		if len(desc.GenericName) > 0 {
			vr = append(vr, newValidationWarning(
				fmt.Sprintf("description.%s.genericName", lang),
				"This key is DEPRECATED and will be removed in the future. It's safe to drop it",
			))
		}

		if checksNetwork && desc.Documentation != nil && !hasFieldError(results, "description."+lang+".documentation") {
			if reachable, err := parser.isReachable(ctx, *(*url.URL)(desc.Documentation)); !reachable {
				vr = append(vr, newUnreachableError(
					fmt.Sprintf("description.%s.documentation", lang), desc.Documentation, err,
				))
			}
		}

		if checksNetwork && desc.APIDocumentation != nil && !hasFieldError(results, "description."+lang+".apiDocumentation") {
			if reachable, err := parser.isReachable(ctx, *(*url.URL)(desc.APIDocumentation)); !reachable {
				vr = append(vr, newUnreachableError(
					fmt.Sprintf("description.%s.apiDocumentation", lang), desc.APIDocumentation, err,
				))
			}
		}

		for i, v := range desc.Screenshots {
			keyName := fmt.Sprintf("description.%s.screenshots[%d]", lang, i)
			if err := isRepositoryPathOrURL(v, keyName); err != nil {
				vr = append(vr, err)
			} else if !parser.disableExternalChecks {
				u := parser.resolveFile(ctx, keyName, v, baseURL, network, &vr)
				if u != nil {
					isImage, err := parser.isImageFile(ctx, *u, network)
					if !isImage {
						vr = append(vr, newNotImageError(keyName, v, err))
					}
				}
			}
		}

		if len(desc.Videos) > 0 {
			vr = append(vr, newValidationWarning(
				fmt.Sprintf("description.%s.videos", lang),
				"This key is DEPRECATED and will be removed in the future. "+
					"Link videos from the documentation or the website instead",
			))
		}

		for i, v := range desc.Videos {
			if v == nil {
				continue
			}

			err := parser.checkOEmbedURL((*url.URL)(v))
			if err != nil {
				vr = append(vr, newValidationErrorf(
					fmt.Sprintf("description.%s.videos[%d]", lang, i),
					"'%s' is not a valid video URL supporting oEmbed: %s", v, err.Error(),
				))
			}
		}
	}

	it := publiccodev0.IT
	// Let's save the exact case the file uses or the warnings get
	// no line and column.
	itKey := "IT"

	if publiccodev0.IT != nil {
		vr = append(vr, newValidationWarning(
			"IT",
			"This key is DEPRECATED and will be removed in the future. Migrate its keys as their warnings say, then drop it",
		))
	}

	if publiccodev0.It != nil {
		vr = append(vr, newValidationWarning(
			"it",
			"This key is DEPRECATED and will be removed in the future. Migrate its keys as their warnings say, then drop it",
		))

		it = publiccodev0.It
		itKey = "it"
	}

	if publiccodev0.IT != nil && publiccodev0.It != nil {
		vr = append(vr, newValidationError("it", "'IT' key already present. Remove this key"))

		it = publiccodev0.IT
		itKey = "IT"
	}

	if it != nil {
		if it.Conforme != nil {
			if it.Conforme.GDPR != nil && *it.Conforme.GDPR {
				vr = append(vr, newValidationWarning(
					itKey+".conforme.gdpr",
					"This key is DEPRECATED and will be removed in the future. "+
						"Add a 'supports' entry with id 'alias:gdpr' instead",
				))
			} else {
				vr = append(vr, newValidationWarning(
					itKey+".conforme",
					"This key is DEPRECATED and will be removed in the future. It's safe to drop it",
				))
			}
		}

		if it.Riuso.CodiceIPA != "" {
			if sharedValidate.Var(it.Riuso.CodiceIPA, "is_italian_ipa_code") == nil {
				vr = append(vr, newValidationWarningf(
					itKey+".riuso.codiceIPA",
					"This key is DEPRECATED and will be removed in the future. "+
						"Use 'organisation.uri' and set it to 'urn:x-italian-pa:%s' instead",
					it.Riuso.CodiceIPA,
				))
			}
		}

		platforms := []struct {
			key string
			set bool
		}{
			{"spid", it.Piattaforme.SPID},
			{"pagopa", it.Piattaforme.PagoPa},
			{"cie", it.Piattaforme.CIE},
			{"anpr", it.Piattaforme.ANPR},
			{"io", it.Piattaforme.Io},
		}

		for _, p := range platforms {
			if p.set {
				vr = append(vr, newValidationWarningf(
					itKey+".piattaforme."+p.key,
					"This key is DEPRECATED and will be removed in the future. "+
						"Add a 'supports' entry with id 'alias:%s' instead",
					p.key,
				))
			}
		}
	}

	vr = append(vr, deprecatedLicenseWarnings("legal.license", publiccodev0.Legal.License)...)

	if len(vr) == 0 {
		return nil
	}

	return vr
}

// validateFieldsV1 validates publiccode.yml with additional rules not validatable
// with go-playground/validator
// It returns any error encountered as ValidationResults.
func validateFieldsV1(
	ctx context.Context, publiccode PublicCode, parser *Parser, results ValidationResults, network bool, baseURL *url.URL,
) error {
	publiccodev1, ok := publiccode.(*PublicCodeV1)
	if !ok {
		return fmt.Errorf("internal: expected *PublicCodeV1, got %T", publiccode) //nolint:err113 // dynamic type name
	}

	parser = parser.withURLChecks()

	var vr ValidationResults

	checksNetwork := network && !parser.disableExternalChecks

	if checksNetwork && publiccodev1.URL != nil && !hasFieldError(results, "url") {
		if reachable, err := parser.isReachable(ctx, *(*url.URL)(publiccodev1.URL)); !reachable {
			vr = append(vr, newUnreachableError("url", publiccodev1.URL, err))
		}

		if !parser.isRepo(ctx, (*url.URL)(publiccodev1.URL)) {
			vr = append(vr, newValidationError("url", "is not a valid code repository"))
		}
	}

	if checksNetwork && publiccodev1.LandingURL != nil && !hasFieldError(results, "landingURL") {
		if reachable, err := parser.isReachable(ctx, *(*url.URL)(publiccodev1.LandingURL)); !reachable {
			vr = append(vr, newUnreachableError("landingURL", publiccodev1.LandingURL, err))
		}
	}

	if checksNetwork && publiccodev1.Roadmap != nil && !hasFieldError(results, "roadmap") {
		if reachable, err := parser.isReachable(ctx, *(*url.URL)(publiccodev1.Roadmap)); !reachable {
			vr = append(vr, newUnreachableError("roadmap", publiccodev1.Roadmap, err))
		}
	}

	if publiccodev1.Logo != nil && *publiccodev1.Logo != "" {
		if _, err := isRelativePathOrURL(*publiccodev1.Logo, "logo"); err != nil {
			vr = append(vr, err)
		} else if !parser.disableExternalChecks {
			u := parser.resolveFile(ctx, "logo", *publiccodev1.Logo, baseURL, network, &vr)
			if u != nil {
				validLogo, err := parser.validLogo(ctx, *u, network)
				if !validLogo {
					vr = append(vr, newValidationError("logo", err.Error()).withCause(err))
				}
			}
		}
	}

	if publiccodev1.IntendedAudience != nil {
		// This is not ideal, but we need to revalidate the countries
		// here, because otherwise we could get a warning and the advice
		// to use uppercase on an invalid country.
		if publiccodev1.IntendedAudience.Countries != nil {
			for i, c := range *publiccodev1.IntendedAudience.Countries {
				if sharedValidate.Var(c, "iso3166_1_alpha2_lower_or_upper") == nil && c == strings.ToLower(c) {
					vr = append(vr, newValidationWarningf(
						fmt.Sprintf("intendedAudience.countries[%d]", i),
						"Lowercase country codes are DEPRECATED. Use uppercase instead ('%s')", strings.ToUpper(c),
					))
				}
			}
		}

		if publiccodev1.IntendedAudience.UnsupportedCountries != nil {
			for i, c := range *publiccodev1.IntendedAudience.UnsupportedCountries {
				if sharedValidate.Var(c, "iso3166_1_alpha2_lower_or_upper") == nil && c == strings.ToLower(c) {
					vr = append(vr, newValidationWarningf(
						fmt.Sprintf("intendedAudience.unsupportedCountries[%d]", i),
						"Lowercase country codes are DEPRECATED. Use uppercase instead ('%s')", strings.ToUpper(c),
					))
				}
			}
		}
	}

	for lang, desc := range publiccodev1.Description {
		if checksNetwork && desc.Documentation != nil && !hasFieldError(results, "description."+lang+".documentation") {
			if reachable, err := parser.isReachable(ctx, *(*url.URL)(desc.Documentation)); !reachable {
				vr = append(vr, newUnreachableError(
					fmt.Sprintf("description.%s.documentation", lang), desc.Documentation, err,
				))
			}
		}

		if checksNetwork && desc.APIDocumentation != nil && !hasFieldError(results, "description."+lang+".apiDocumentation") {
			if reachable, err := parser.isReachable(ctx, *(*url.URL)(desc.APIDocumentation)); !reachable {
				vr = append(vr, newUnreachableError(
					fmt.Sprintf("description.%s.apiDocumentation", lang), desc.APIDocumentation, err,
				))
			}
		}

		for i, v := range desc.Screenshots {
			keyName := fmt.Sprintf("description.%s.screenshots[%d]", lang, i)
			if _, err := isRelativePathOrURL(v, keyName); err != nil {
				vr = append(vr, err)
			} else if !parser.disableExternalChecks {
				u := parser.resolveFile(ctx, keyName, v, baseURL, network, &vr)
				if u != nil {
					isImage, err := parser.isImageFile(ctx, *u, network)
					if !isImage {
						vr = append(vr, newNotImageError(keyName, v, err))
					}
				}
			}
		}

		for i, v := range desc.Videos {
			if v == nil {
				continue
			}

			err := parser.checkOEmbedURL((*url.URL)(v))
			if err != nil {
				vr = append(vr, newValidationErrorf(
					fmt.Sprintf("description.%s.videos[%d]", lang, i),
					"'%s' is not a valid video URL supporting oEmbed: %s", v, err.Error(),
				))
			}
		}
	}

	vr = append(vr, deprecatedLicenseWarnings("legal.license", publiccodev1.Legal.License)...)

	if len(vr) == 0 {
		return nil
	}

	return vr
}

// isRepositoryPathOrURL is isRelativePathOrURL with the Standard's rule
// that a path must not refer to a file outside the repository.
func isRepositoryPathOrURL(content string, keyName string) error {
	isURL := urlSchemeRegexp.MatchString(content)

	if !isURL && !strings.HasPrefix(content, "/") {
		if cleaned := path.Clean(content); cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			return newValidationError(keyName, "refers to a file outside the repository")
		}
	}

	_, err := isRelativePathOrURL(content, keyName)

	return err
}

// isRelativePathOrURL checks whether the field contains either a relative filename
// or an HTTP URL.
func isRelativePathOrURL(content string, keyName string) (bool, error) {
	if strings.HasPrefix(content, "/") {
		return false, newValidationError(keyName, "is an absolute path. Only relative paths or HTTP(s) URLs allowed")
	}

	// Not url.Parse: it fails on values like "file:///%zz", which would then
	// pass as relative paths. URL schemes are case-insensitive (RFC 3986).
	if m := urlSchemeRegexp.FindStringSubmatch(content); m != nil {
		switch scheme := strings.ToLower(m[1]); scheme {
		case "http", "https":
			return true, nil
		case "file":
			return false, newValidationError(keyName, "is a file:// URL. Only relative paths or HTTP(s) URLs allowed")
		default:
			return false, newValidationErrorf(
				keyName, "has an unsupported URL scheme '%s'. Only relative paths or HTTP(s) URLs allowed", scheme,
			)
		}
	}

	return true, nil
}
