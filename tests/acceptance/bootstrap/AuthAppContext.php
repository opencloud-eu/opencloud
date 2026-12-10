<?php declare(strict_types=1);
/**
 * @author Niraj Acharya <niraj@jankaritech.com>
 * @copyright Copyright (c) 2024 Niraj Acharya niraj@jankaritech.com
 *
 * This code is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License,
 * as published by the Free Software Foundation;
 * either version 3 of the License, or any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program. If not, see <http://www.gnu.org/licenses/>
 *
 */

use Behat\Behat\Context\Context;
use Behat\Behat\Hook\Scope\BeforeScenarioScope;
use TestHelpers\BehatHelper;
use TestHelpers\AuthAppHelper;
use Behat\Step\Given;
use Behat\Step\When;
use PHPUnit\Framework\Assert;

require_once 'bootstrap.php';

/**
 * AuthApp context
 */
class AuthAppContext implements Context {
	private FeatureContext $featureContext;
	private AuthContext $authContext;
	private string $lastCreatedAppToken = '';

	/**
	 * @BeforeScenario
	 *
	 * @param BeforeScenarioScope $scope
	 *
	 * @return void
	 */
	public function before(BeforeScenarioScope $scope): void {
		// Get the environment
		$environment = $scope->getEnvironment();
		// Get all the contexts you need in this context
		$this->featureContext = BehatHelper::getContext($scope, $environment, 'FeatureContext');
		$this->authContext = BehatHelper::getContext($scope, $environment, 'AuthContext');
	}

	/**
	 *
	 * @param string $user
	 * @param string $expiration
	 *
	 * @return void
	 */
	#[When('user :user creates app token with expiration time :expiration using the auth-app API')]
	public function userCreatesAppTokenWithExpirationTimeUsingTheAuthAppApi(string $user, string $expiration): void {
		$this->featureContext->setResponse(
			AuthAppHelper::createAppAuthToken(
				$this->featureContext->getBaseUrl(),
				$this->featureContext->getActualUsername($user),
				$this->featureContext->getPasswordForUser($user),
				["expiry" => $expiration],
			)
		);
	}

	/**
	 *
	 * @param string $user
	 * @param string $expiration
	 * @param string $label
	 *
	 * @return void
	 */
	#[When('user :user creates app token with expiration time :expiration and label :label using the auth-app API')]
	public function userCreatesAppTokenWithExpirationTimeAndLabelUsingTheAuthAppApi(
		string $user,
		string $expiration,
		string $label,
	): void {
		$this->featureContext->setResponse(
			AuthAppHelper::createAppAuthToken(
				$this->featureContext->getBaseUrl(),
				$this->featureContext->getActualUsername($user),
				$this->featureContext->getPasswordForUser($user),
				["expiry" => $expiration, "label" => $label],
			)
		);
	}

	/**
	 *
	 * @param string $user
	 * @param string $expiration
	 *
	 * @return void
	 */
	#[Given('user :user has created app token with expiration time :expiration using the auth-app API')]
	public function userHasCreatedAppTokenWithExpirationTime(string $user, string $expiration): void {
		$response = AuthAppHelper::createAppAuthToken(
			$this->featureContext->getBaseUrl(),
			$this->featureContext->getActualUsername($user),
			$this->featureContext->getPasswordForUser($user),
			["expiry" => $expiration]
		);
		$this->featureContext->theHTTPStatusCodeShouldBe(200, "", $response);
		$this->lastCreatedAppToken = $this->featureContext->getJsonDecodedResponse($response)["token"];
	}

	/**
	 *
	 * @param string $user
	 *
	 * @return void
	 */
	#[When('user :user lists all created tokens using the auth-app API')]
	public function userListsAllCreatedTokensUsingTheAuthAppApi(string $user): void {
		$this->featureContext->setResponse(
			AuthAppHelper::listAllAppAuthTokensForUser(
				$this->featureContext->getBaseUrl(),
				$this->featureContext->getActualUsername($user),
				$this->featureContext->getPasswordForUser($user),
			)
		);
	}

	/**
	 *
	 * @param string $impersonatedUser
	 * @param string $expiration
	 *
	 * @return void
	 */
	#[Given('the administrator has created app token for user :impersonatedUser with expiration time :expiration using the auth-app API')]
	public function theAdministratorHasCreatedAppTokenWithExpirationTimeImpersonatingUserUsingTheAuthAppApi(
		string $impersonatedUser,
		string $expiration,
	): void {
		$response = AuthAppHelper::createAppAuthToken(
			$this->featureContext->getBaseUrl(),
			$this->featureContext->getAdminUsername(),
			$this->featureContext->getAdminPassword(),
			[
				"expiry" => $expiration,
				"userName" => $this->featureContext->getActualUsername($impersonatedUser)
			],
		);
		$this->featureContext->theHTTPStatusCodeShouldBe(
			200,
			"Failed creating auth-app token\n"
			. "HTTP status code 200 is not the expected value " . $response->getStatusCode(),
			$response
		);
		$this->lastCreatedAppToken = $this->featureContext->getJsonDecodedResponse($response)["token"];
	}

	/**
	 *
	 * @param string $user
	 * @param string $destination
	 *
	 * @return void
	 */
	#[When('user :user creates folder :destination using the last created app token')]
	public function userCreatesFolderUsingTheLastCreatedAppToken(string $user, string $destination): void {
		// basic auth with the app token: the default request helpers would log in with it to get a bearer token
		Assert::assertNotEmpty(
			$this->lastCreatedAppToken,
			"No app token was stored by an earlier step, see the steps that set lastCreatedAppToken"
		);
		$user = $this->featureContext->getActualUsername($user);
		$this->featureContext->setResponse(
			$this->authContext->sendRequest(
				"/dav/files/$user/" . \ltrim($destination, "/"),
				"MKCOL",
				null,
				$this->authContext->createBasicAuthHeader($user, $this->lastCreatedAppToken),
			)
		);
	}

	/**
	 *
	 * @param string $impersonatedUser
	 * @param string $expiration
	 *
	 * @return void
	 */
	#[When('the administrator creates app token for user :impersonatedUser with expiration time :expiration using the auth-app API')]
	public function theAdministratorCreatesAppTokenForUserWithExpirationTimeViaAuthAppApi(
		string $impersonatedUser,
		string $expiration,
	): void {
		$this->featureContext->setResponse(
			AuthAppHelper::createAppAuthToken(
				$this->featureContext->getBaseUrl(),
				$this->featureContext->getAdminUsername(),
				$this->featureContext->getAdminPassword(),
				[
					"expiry" => $expiration,
					"userName" => $this->featureContext->getActualUsername($impersonatedUser)
				],
			)
		);
	}

	/**
	 *
	 * @param string $impersonatedUser
	 * @param string $expiration
	 * @param string $label
	 *
	 * @return void
	 */
	#[When('the administrator creates app token for user :impersonatedUser with expiration time :expiration and label :label using the auth-app API')]
	public function theAdministratorCreatesAppTokenForUserWithExpirationTimeAndLabelViaAuthAppApi(
		string $impersonatedUser,
		string $expiration,
		string $label,
	): void {
		$this->featureContext->setResponse(
			AuthAppHelper::createAppAuthToken(
				$this->featureContext->getBaseUrl(),
				$this->featureContext->getAdminUsername(),
				$this->featureContext->getAdminPassword(),
				[
					"expiry" => $expiration,
					"userName" => $this->featureContext->getActualUsername($impersonatedUser),
					"label" => $label,
				],
			)
		);
	}
}
