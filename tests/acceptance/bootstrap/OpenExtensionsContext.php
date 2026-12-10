<?php declare(strict_types=1);
/**
 * @author OpenCloud GmbH <mail@opencloud.eu>
 * @copyright Copyright (c) 2026 OpenCloud GmbH <mail@opencloud.eu>
 * SPDX-License-Identifier: Apache-2.0
 */

use Behat\Behat\Context\Context;
use Behat\Behat\Hook\Scope\BeforeScenarioScope;
use Behat\Gherkin\Node\PyStringNode;
use Behat\Gherkin\Node\TableNode;
use Behat\Step\Given;
use Behat\Step\Then;
use Behat\Step\When;
use PHPUnit\Framework\Assert;
use Psr\Http\Message\ResponseInterface;
use TestHelpers\BehatHelper;
use TestHelpers\GraphHelper;
use TestHelpers\HttpRequestHelper;
use TestHelpers\WebDavHelper;

require_once 'bootstrap.php';

/**
 * Acceptance test steps for the open extensions of a driveItem, over the Graph
 * API and over WebDAV
 */
class OpenExtensionsContext implements Context {
	private const EXTENSIONS_NAMESPACE = 'http://opencloud.eu/ns/extensions/';
	private const XSI_NAMESPACE = 'http://www.w3.org/2001/XMLSchema-instance';
	private const OC_NAMESPACE = 'http://owncloud.org/ns';

	private FeatureContext $featureContext;
	private SpacesContext $spacesContext;

	/**
	 * This will run before EVERY scenario.
	 * It will set the properties for this object.
	 *
	 * @BeforeScenario
	 *
	 * @param BeforeScenarioScope $scope
	 *
	 * @return void
	 */
	public function before(BeforeScenarioScope $scope): void {
		// Get the environment
		$environment = $scope->getEnvironment();
		// Get all the contexts you need in this context from here
		$this->featureContext = BehatHelper::getContext($scope, $environment, 'FeatureContext');
		$this->spacesContext = BehatHelper::getContext($scope, $environment, 'SpacesContext');
	}

	/**
	 * @param string $user
	 * @param string $method
	 * @param string $extension empty for the list of all extensions
	 * @param string $file
	 * @param string $space
	 * @param string|null $body
	 *
	 * @return ResponseInterface
	 * @throws Exception
	 */
	private function sendGraphRequest(
		string $user,
		string $method,
		string $extension,
		string $file,
		string $space,
		?string $body = null
	): ResponseInterface {
		$spaceId = $this->spacesContext->getSpaceIdByName($user, $space);
		$fileId = $this->spacesContext->getFileId($user, $space, $file);
		$path = "drives/$spaceId/items/$fileId/extensions";
		if ($extension !== '') {
			$path .= "/$extension";
		}
		return HttpRequestHelper::sendRequest(
			GraphHelper::getBetaFullUrl($this->featureContext->getBaseUrl(), $path),
			$this->featureContext->getStepLineRef(),
			$method,
			$user,
			$this->featureContext->getPasswordForUser($user),
			['Content-Type' => 'application/json'],
			$body
		);
	}

	/**
	 * @param string $user
	 * @param string $method
	 * @param string $file
	 * @param string $space
	 * @param string $extension
	 * @param string $body the content of the request element, with the prefix p for the extension
	 * @param string $element the request element: propfind or propertyupdate
	 *
	 * @return ResponseInterface
	 * @throws Exception
	 */
	private function sendDavRequest(
		string $user,
		string $method,
		string $file,
		string $space,
		string $extension,
		string $body,
		string $element
	): ResponseInterface {
		$spaceId = $this->spacesContext->getSpaceIdByName($user, $space);
		$url = \rtrim($this->featureContext->getBaseUrl(), '/')
			. '/' . WebDavHelper::getDavPath(WebDavHelper::DAV_VERSION_SPACES, $spaceId)
			. '/' . \ltrim($file, '/');
		$xml = '<?xml version="1.0"?>'
			. "<d:$element xmlns:d=\"DAV:\""
			. ' xmlns:xsi="' . self::XSI_NAMESPACE . '"'
			. ' xmlns:xs="http://www.w3.org/2001/XMLSchema"'
			. ' xmlns:oc="' . self::OC_NAMESPACE . '"'
			. ' xmlns:p="' . self::EXTENSIONS_NAMESPACE . $extension . '">'
			. $body
			. "</d:$element>";
		return HttpRequestHelper::sendRequest(
			$url,
			$this->featureContext->getStepLineRef(),
			$method,
			$user,
			$this->featureContext->getPasswordForUser($user),
			['Content-Type' => 'application/xml', 'Depth' => '0'],
			$xml
		);
	}

	/**
	 * @param string $user
	 * @param string $extension
	 * @param string $file
	 * @param string $space
	 * @param PyStringNode $body
	 *
	 * @return void
	 * @throws Exception
	 */
	#[When('user :user sets the open extension :extension of file :file in space :space using the Graph API to:')]
	public function userSetsTheOpenExtensionUsingTheGraphApi(
		string $user,
		string $extension,
		string $file,
		string $space,
		PyStringNode $body
	): void {
		$this->featureContext->setResponse(
			$this->sendGraphRequest($user, 'PUT', $extension, $file, $space, $body->getRaw())
		);
	}

	/**
	 * @param string $user
	 * @param string $extension
	 * @param string $file
	 * @param string $space
	 * @param PyStringNode $body
	 *
	 * @return void
	 * @throws Exception
	 */
	#[Given('user :user has set the open extension :extension of file :file in space :space using the Graph API to:')]
	public function userHasSetTheOpenExtensionUsingTheGraphApi(
		string $user,
		string $extension,
		string $file,
		string $space,
		PyStringNode $body
	): void {
		$response = $this->sendGraphRequest($user, 'PUT', $extension, $file, $space, $body->getRaw());
		Assert::assertContains(
			$response->getStatusCode(),
			[200, 201],
			"could not set the open extension $extension: " . $response->getBody()->getContents()
		);
	}

	/**
	 * @param string $user
	 * @param string $file
	 * @param string $space
	 * @param PyStringNode $body the extension with its name
	 *
	 * @return void
	 * @throws Exception
	 */
	#[When('user :user creates an open extension of file :file in space :space using the Graph API with:')]
	public function userCreatesAnOpenExtensionUsingTheGraphApi(
		string $user,
		string $file,
		string $space,
		PyStringNode $body
	): void {
		$this->featureContext->setResponse(
			$this->sendGraphRequest($user, 'POST', '', $file, $space, $body->getRaw())
		);
	}

	/**
	 * @param string $user
	 * @param string $extension
	 * @param string $file
	 * @param string $space
	 * @param PyStringNode $body
	 *
	 * @return void
	 * @throws Exception
	 */
	#[When('user :user updates the open extension :extension of file :file in space :space using the Graph API with:')]
	public function userUpdatesTheOpenExtensionUsingTheGraphApi(
		string $user,
		string $extension,
		string $file,
		string $space,
		PyStringNode $body
	): void {
		$this->featureContext->setResponse(
			$this->sendGraphRequest($user, 'PATCH', $extension, $file, $space, $body->getRaw())
		);
	}

	/**
	 * @param string $user
	 * @param string $extension
	 * @param string $file
	 * @param string $space
	 *
	 * @return void
	 * @throws Exception
	 */
	#[When('user :user gets the open extension :extension of file :file in space :space using the Graph API')]
	public function userGetsTheOpenExtensionUsingTheGraphApi(
		string $user,
		string $extension,
		string $file,
		string $space
	): void {
		$this->featureContext->setResponse(
			$this->sendGraphRequest($user, 'GET', $extension, $file, $space)
		);
	}

	/**
	 * @param string $user
	 * @param string $extension
	 * @param string $file
	 * @param string $space
	 *
	 * @return void
	 * @throws Exception
	 */
	#[When('user :user deletes the open extension :extension of file :file in space :space using the Graph API')]
	public function userDeletesTheOpenExtensionUsingTheGraphApi(
		string $user,
		string $extension,
		string $file,
		string $space
	): void {
		$this->featureContext->setResponse(
			$this->sendGraphRequest($user, 'DELETE', $extension, $file, $space)
		);
	}

	/**
	 * @param PyStringNode $expected
	 *
	 * @return void
	 * @throws Exception
	 */
	#[Then('the open extension in the response should be:')]
	public function theOpenExtensionInTheResponseShouldBe(PyStringNode $expected): void {
		$body = (string)$this->featureContext->getResponse()->getBody();
		Assert::assertEquals(
			\json_decode($expected->getRaw(), true, 512, JSON_THROW_ON_ERROR),
			\json_decode($body, true, 512, JSON_THROW_ON_ERROR),
			"the open extension in the response is not the expected one: $body"
		);
	}

	/**
	 * a number keeps the spelling the client wrote, which a decoded JSON document does not tell
	 *
	 * @param string $text
	 *
	 * @return void
	 */
	#[Then('the open extension in the response should spell :text')]
	public function theOpenExtensionInTheResponseShouldSpell(string $text): void {
		$body = (string)$this->featureContext->getResponse()->getBody();
		Assert::assertStringContainsString($text, $body);
	}

	/**
	 * @param string $user
	 * @param string $query
	 *
	 * @return void
	 * @throws Exception
	 */
	#[When('user :user searches for :query using the Graph API with the open extensions of the hits')]
	public function userSearchesUsingTheGraphApiWithTheOpenExtensions(string $user, string $query): void {
		// the index follows a change asynchronously, as in the WebDAV search steps
		\sleep(2);
		$body = \json_encode(
			['requests' => [['entityTypes' => ['driveItem'], 'query' => ['queryString' => $query]]]],
			JSON_THROW_ON_ERROR
		);
		$this->featureContext->setResponse(
			HttpRequestHelper::sendRequest(
				GraphHelper::getBetaFullUrl($this->featureContext->getBaseUrl(), 'search/query?$expand=extensions'),
				$this->featureContext->getStepLineRef(),
				'POST',
				$user,
				$this->featureContext->getPasswordForUser($user),
				['Content-Type' => 'application/json'],
				$body
			)
		);
	}

	/**
	 * the driveItems of the hits in the last response, by name
	 *
	 * @return array
	 * @throws Exception
	 */
	private function graphSearchHits(): array {
		$body = (string)$this->featureContext->getResponse()->getBody();
		$decoded = \json_decode($body, true, 512, JSON_THROW_ON_ERROR);
		$hits = [];
		foreach ($decoded['value'][0]['hitsContainers'][0]['hits'] ?? [] as $hit) {
			$hits[$hit['resource']['name']] = $hit['resource'];
		}
		return $hits;
	}

	/**
	 * @param TableNode $files one file name per row
	 *
	 * @return void
	 * @throws Exception
	 */
	#[Then('the Graph search result should contain only these files:')]
	public function theGraphSearchResultShouldContainOnlyTheseFiles(TableNode $files): void {
		$expected = \array_column($files->getRows(), 0);
		$actual = \array_keys($this->graphSearchHits());
		\sort($expected);
		\sort($actual);
		Assert::assertSame($expected, $actual, 'the files in the Graph search result');
	}

	/**
	 * @param string $file
	 * @param PyStringNode $expected
	 *
	 * @return void
	 * @throws Exception
	 */
	#[Then('file :file in the Graph search result should have the open extension:')]
	public function fileInTheGraphSearchResultShouldHaveTheOpenExtension(string $file, PyStringNode $expected): void {
		$hits = $this->graphSearchHits();
		Assert::assertArrayHasKey($file, $hits, "the file $file is not in the Graph search result");
		Assert::assertEquals(
			[\json_decode($expected->getRaw(), true, 512, JSON_THROW_ON_ERROR)],
			$hits[$file]['extensions'] ?? null,
			"the open extensions of the file $file in the Graph search result"
		);
	}

	/**
	 * @param string $user
	 * @param string $file
	 * @param string $space
	 * @param string $extension
	 * @param PyStringNode $body the set and remove elements, with the prefix p for the extension
	 *
	 * @return void
	 * @throws Exception
	 */
	#[When('user :user updates the properties of file :file in space :space in the namespace of the open extension :extension using the WebDAV API with:')]
	public function userUpdatesThePropertiesInTheNamespaceOfTheOpenExtension(
		string $user,
		string $file,
		string $space,
		string $extension,
		PyStringNode $body
	): void {
		$this->featureContext->setResponse(
			$this->sendDavRequest($user, 'PROPPATCH', $file, $space, $extension, $body->getRaw(), 'propertyupdate')
		);
	}

	/**
	 * @param string $user
	 * @param string $file
	 * @param string $space
	 * @param string $extension
	 * @param PyStringNode $body
	 *
	 * @return void
	 * @throws Exception
	 */
	#[Given('user :user has updated the properties of file :file in space :space in the namespace of the open extension :extension using the WebDAV API with:')]
	public function userHasUpdatedThePropertiesInTheNamespaceOfTheOpenExtension(
		string $user,
		string $file,
		string $space,
		string $extension,
		PyStringNode $body
	): void {
		$response = $this->sendDavRequest(
			$user,
			'PROPPATCH',
			$file,
			$space,
			$extension,
			$body->getRaw(),
			'propertyupdate'
		);
		$content = $response->getBody()->getContents();
		Assert::assertSame(207, $response->getStatusCode(), "could not update the properties: $content");
		Assert::assertSame(
			0,
			\preg_match('#<d:status>HTTP/1\.1 (?!20[04] )#', $content),
			"a property was not written: $content"
		);
	}

	/**
	 * @param string $user
	 * @param string $file
	 * @param string $space
	 * @param string $extension
	 * @param TableNode $properties one property name per row
	 *
	 * @return void
	 * @throws Exception
	 */
	#[When('user :user gets the following properties of file :file in space :space in the namespace of the open extension :extension using the WebDAV API:')]
	public function userGetsThePropertiesInTheNamespaceOfTheOpenExtension(
		string $user,
		string $file,
		string $space,
		string $extension,
		TableNode $properties
	): void {
		$props = '';
		foreach ($properties->getRows() as $row) {
			$props .= "<p:$row[0]/>";
		}
		$this->featureContext->setResponse(
			$this->sendDavRequest($user, 'PROPFIND', $file, $space, $extension, "<d:prop>$props</d:prop>", 'propfind')
		);
	}

	/**
	 * the element of a property in the multistatus of the last response, with the status of its propstat
	 *
	 * @param string $extension
	 * @param string $property
	 *
	 * @return array [DOMElement, string]
	 * @throws Exception
	 */
	private function propertyInResponse(string $extension, string $property): array {
		$body = (string)$this->featureContext->getResponse()->getBody();
		$doc = new DOMDocument();
		Assert::assertTrue($doc->loadXML($body), "the response is no XML: $body");
		$xpath = new DOMXPath($doc);
		$xpath->registerNamespace('d', 'DAV:');
		$namespace = self::EXTENSIONS_NAMESPACE . $extension;
		$elements = $xpath->query(
			"//d:propstat/d:prop/*[namespace-uri()='$namespace' and local-name()='$property']"
		);
		Assert::assertSame(1, $elements->length, "expected the property $property once in: $body");
		$element = $elements->item(0);
		$status = $xpath->query('../../d:status', $element)->item(0)->textContent;
		return [$element, $status];
	}

	/**
	 * @param string $property
	 * @param string $extension
	 * @param string $value
	 * @param string $type the xsi:type of the property, empty for none
	 *
	 * @return void
	 * @throws Exception
	 */
	#[Then('the response should contain the property :property of the open extension :extension with value :value and type :type')]
	public function theResponseShouldContainThePropertyWithValueAndType(
		string $property,
		string $extension,
		string $value,
		string $type
	): void {
		[$element, $status] = $this->propertyInResponse($extension, $property);
		Assert::assertStringContainsString('200', $status, "the property $property has the status $status");
		Assert::assertSame($value, $element->textContent, "the value of the property $property");
		Assert::assertSame(
			$type,
			$element->getAttributeNS(self::XSI_NAMESPACE, 'type'),
			"the type of the property $property"
		);
	}

	/**
	 * @param string $property
	 * @param string $extension
	 * @param string $shouldOrNot
	 *
	 * @return void
	 * @throws Exception
	 */
	#[Then('/^the property "([^"]*)" of the open extension "([^"]*)" in the response should (not |)be marked as searchable$/')]
	public function thePropertyInTheResponseShouldBeMarkedAsSearchable(
		string $property,
		string $extension,
		string $shouldOrNot
	): void {
		[$element] = $this->propertyInResponse($extension, $property);
		$expected = $shouldOrNot === '' ? 'true' : '';
		Assert::assertSame(
			$expected,
			$element->getAttributeNS(self::OC_NAMESPACE, 'searchable'),
			"the searchable mark of the property $property"
		);
	}

	/**
	 * @param string $property
	 * @param string $extension
	 * @param string $status the status code of the propstat the property is in
	 *
	 * @return void
	 * @throws Exception
	 */
	#[Then('the property :property of the open extension :extension in the response should have the status :status')]
	public function thePropertyInTheResponseShouldHaveTheStatus(
		string $property,
		string $extension,
		string $status
	): void {
		[, $actual] = $this->propertyInResponse($extension, $property);
		Assert::assertStringContainsString($status, $actual, "the status of the property $property");
	}
}
